/*
   Copyright 2026 Docker Compose CLI authors

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package ui

import (
	"context"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// harness drives the model without a terminal: it runs the tea.Cmds it
// returns (with a timeout, since stream waits can block) and feeds the
// resulting messages back, so that screens are testable without a daemon.
type harness struct {
	t      *testing.T
	m      Model
	fake   *fake.Fake
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	act    *idleGauge   // what the stream pumps still hold
	live   atomic.Int64 // commands started and not yet delivered
	mu     sync.Mutex
	queue  []tea.Msg
	keys   int
	clock  time.Time
}

type harnessOpts struct {
	w, h     int
	dark     bool
	noColor  bool
	readOnly bool
	ticks    bool          // the periodic tick runs for real (only to test the tick chain itself)
	noteTTL  time.Duration // zero: toasts never expire on their own, no timer is left sleeping
	home     string
	start    string
	fake     *fake.Fake
	wrap     func(client.Client) client.Client // puts a decorator around the fake
	open     func(string) error
	exec     func(*exec.Cmd, tea.ExecCallback) tea.Cmd
}

func newHarness(t *testing.T, o harnessOpts) *harness {
	t.Helper()
	if o.w == 0 {
		o.w, o.h = 200, 50
	}
	if o.fake == nil {
		o.fake = fake.Shop()
	}
	ctx, cancel := context.WithCancel(t.Context())
	ctx, act := withIdleGauge(ctx)
	th := NewTheme(o.dark)
	th.NoColor = o.noColor
	h := &harness{t: t, fake: o.fake, act: act, ctx: ctx, cancel: cancel, clock: fake.Clock}
	if o.noteTTL == 0 {
		o.noteTTL = -1
	}
	h.m = New(Options{
		NoteTTL: o.noteTTL, ArmDelay: -1,
		Context: ctx, Client: wrapClient(o), Theme: th, ReadOnly: o.readOnly, Home: o.home, StartDir: o.start,
		Clock: h.clockNow, NoTick: !o.ticks, LogCap: 500, OpenURL: o.open, Exec: o.exec,
	})
	t.Cleanup(func() {
		cancel()
		h.m.Shutdown()
		done := make(chan struct{})
		go func() { h.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("harness goroutines did not stop")
		}
	})
	h.apply(h.m.Init())
	h.send(tea.WindowSizeMsg{Width: o.w, Height: o.h})
	h.settle()
	return h
}

// apply schedules a command: its message is delivered when it returns.
func (h *harness) apply(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	h.wg.Add(1)
	h.live.Add(1)
	go func() {
		defer h.wg.Done()
		defer h.live.Add(-1)
		msg := cmd()
		h.deliver(msg) // may start more commands: they count before this one stops
	}()
}

func (h *harness) deliver(msg tea.Msg) {
	if msg == nil {
		return
	}
	// expand batches and sequences
	if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Func {
		for i := 0; i < v.Len(); i++ {
			switch c := v.Index(i).Interface().(type) {
			case tea.Cmd:
				h.apply(c)
			case func() tea.Msg:
				h.apply(c)
			}
		}
		return
	}
	if _, ok := msg.(tea.QuitMsg); ok {
		return
	}
	h.mu.Lock()
	h.queue = append(h.queue, msg)
	h.mu.Unlock()
}

func (h *harness) send(msg tea.Msg) {
	if _, ok := msg.(tea.KeyPressMsg); ok {
		h.keys++
	}
	mm, cmd := h.m.Update(msg)
	h.m = mm.(Model)
	h.apply(cmd)
}

// settle processes queued messages until the system is quiet: nothing is
// queued, no stream holds an item, and every command still running is parked on
// a stream that has nothing to say. A command that is merely about to answer
// (a fake call, a pump collecting its batch) keeps settle waiting for it, so the
// wait follows the work instead of a guessed delay.
func (h *harness) settle() {
	h.t.Helper()
	deadline := time.Now().Add(settleTimeout)
	quiet := 0
	for quiet < 2 {
		h.mu.Lock()
		q := h.queue
		h.queue = nil
		h.mu.Unlock()
		for _, msg := range q {
			if _, ok := msg.(tickMsg); ok {
				continue
			}
			h.send(msg)
		}
		if len(q) == 0 && h.idle() {
			quiet++ // twice, a scheduling quantum apart: a goroutine was about to start or to wake
			runtime.Gosched()
			time.Sleep(200 * time.Microsecond)
			continue
		}
		quiet = 0
		if len(q) == 0 {
			if time.Now().After(deadline) {
				h.t.Fatalf("settle: still busy after %v (running commands %d, parked %d, stream backlog %d)",
					settleTimeout, h.live.Load(), h.act.parked(), h.act.backlog())
			}
			time.Sleep(100 * time.Microsecond)
		}
	}
}

// settleTimeout bounds a settle: past it a command is stuck on something the model does not report.
const settleTimeout = 10 * time.Second

func (h *harness) idle() bool {
	h.mu.Lock()
	queued := len(h.queue)
	h.mu.Unlock()
	return queued == 0 && h.live.Load() == int64(h.act.parked()) && h.act.backlog() == 0
}

// key sends a key press by its string form ("enter", "ctrl+k", "U", "esc").
func (h *harness) key(s string) {
	h.t.Helper()
	h.send(keyMsg(s))
	h.settle()
}

func (h *harness) keysSeq(keys ...string) {
	h.t.Helper()
	for _, k := range keys {
		h.key(k)
	}
}

func keyMsg(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "ctrl+k":
		return tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}
	case "ctrl+u":
		return tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "ctrl+p":
		return tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
	case "ctrl+n":
		return tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}
	}
	r := []rune(s)
	if len(r) == 1 {
		return tea.KeyPressMsg{Code: r[0], Text: s}
	}
	panic("keyMsg: unknown key " + s)
}

// screen returns the plain-text frame.
func (h *harness) screen() string { return ansi.Strip(h.m.render()) }

func (h *harness) contains(s string) bool { return strings.Contains(h.screen(), s) }

// waitContain settles repeatedly until the screen shows s: streams deliver in
// batches, so a frame may legitimately lag behind the last key.
func (h *harness) waitContain(s string) {
	h.t.Helper()
	for i := 0; i < 40 && !h.contains(s); i++ {
		time.Sleep(20 * time.Millisecond)
		h.settle()
	}
	h.mustContain(s)
}

// waitFor settles until cond holds.
func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	for i := 0; i < 50 && !cond(); i++ {
		time.Sleep(20 * time.Millisecond)
		h.settle()
	}
	if !cond() {
		h.t.Fatalf("timed out waiting for %s", what)
	}
}

func (h *harness) mustContain(s string) {
	h.t.Helper()
	if !h.contains(s) {
		h.t.Fatalf("screen does not contain %q:\n%s", s, h.screen())
	}
}

var _ = client.StateHealthy

func windowSize(w, h int) tea.WindowSizeMsg { return tea.WindowSizeMsg{Width: w, Height: h} }

func (h *harness) clockNow() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.clock
}

// advance moves the clock and delivers a tick, as the real one would.
func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	h.clock = h.clock.Add(d)
	h.mu.Unlock()
	h.send(tickMsg{gen: h.m.tickGen})
	h.settle()
}

func wrapClient(o harnessOpts) client.Client {
	if o.wrap != nil {
		return o.wrap(o.fake)
	}
	return o.fake
}
