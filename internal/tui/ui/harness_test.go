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
	"strings"
	"sync"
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
	th := NewTheme(o.dark)
	th.NoColor = o.noColor
	h := &harness{t: t, fake: o.fake, ctx: ctx, cancel: cancel, clock: fake.Clock}
	h.m = New(Options{
		Context: ctx, Client: wrapClient(o), Theme: th, ReadOnly: o.readOnly, Home: o.home, StartDir: o.start,
		Clock: h.clockNow, NoTick: true, LogCap: 500, OpenURL: o.open, Exec: o.exec,
	})
	t.Cleanup(func() {
		cancel()
		h.m.Shutdown()
		done := make(chan struct{})
		go func() { h.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(8 * time.Second): // a toast timer may still be sleeping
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
	go func() {
		defer h.wg.Done()
		msg := cmd()
		h.deliver(msg)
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

// settle processes queued messages until the system is quiet.
func (h *harness) settle() {
	h.t.Helper()
	quiet := 0
	for i := 0; i < 400 && quiet < 3; i++ {
		h.mu.Lock()
		q := h.queue
		h.queue = nil
		h.mu.Unlock()
		if len(q) == 0 {
			quiet++
			time.Sleep(15 * time.Millisecond)
			continue
		}
		quiet = 0
		for _, msg := range q {
			if _, ok := msg.(tickMsg); ok {
				continue
			}
			h.send(msg)
		}
	}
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
