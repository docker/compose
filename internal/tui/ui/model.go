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
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// NonTTYMessage is what the command says when it is not attached to a terminal.
const NonTTYMessage = `docker compose tui needs an interactive terminal; use "docker compose ps", "logs -f" or "events --json" in scripts`

// Minimum terminal size.
const (
	minW, minH = 80, 24
	logCap     = 20000 // lines kept per service
)

// noteTTL is how long a toast stays on screen.
const noteTTL = 6 * time.Second

// armDelay is how long a confirmation ignores enter, so a held key cannot confirm it by accident.
const armDelay = time.Second

// Options configures the model.
type Options struct {
	Context  context.Context
	Client   client.Client
	Theme    Theme
	ReadOnly bool
	// Home and StartDir seed the directory browser.
	Home     string
	StartDir string
	// Clock returns the current time; tests freeze it.
	Clock func() time.Time
	// NoTick disables the periodic tick (tests).
	NoTick bool
	// NoteTTL is how long a toast stays on screen; zero is noteTTL (6 s) and a negative value
	// keeps it until the next one replaces it (tests: no timer is left sleeping).
	NoteTTL time.Duration
	// ArmDelay is the delay before a confirmation accepts enter; zero is armDelay (1 s) and a negative
	// value arms no timer (tests send the arming message themselves).
	ArmDelay time.Duration
	// LogCap overrides the per-service log cap.
	LogCap int
	// OpenURL opens a URL in the browser; nil uses the OS opener.
	OpenURL func(url string) error
	// Exec hands the terminal to a command; nil uses tea.ExecProcess (tests inject it).
	Exec func(*exec.Cmd, tea.ExecCallback) tea.Cmd
	// NoMouse leaves the mouse to the terminal (text selection, scrollback).
	NoMouse bool
	// Settings are the global flags given on the command line (--profile, --env-file...): the `,` overlay starts from them.
	Settings client.Settings
}

type screenID int

const (
	scrProjects screenID = iota
	scrBrowser
	scrCockpit
)

// Model is the root Bubble Tea model.
type Model struct {
	opts   Options
	th     Theme
	width  int
	height int
	now    time.Time
	spin   int

	// tickGen numbers the chain of ticks; tickSlow says that the one in flight
	// is an idle one.
	tickGen  int
	tickSlow bool

	env      client.Env
	engineOK bool

	screen screenID
	prev   screenID // where esc from the browser goes
	note   note
	noteID int

	proj projectsState

	previews    map[string]preview
	previewBusy map[string]bool
	br          browserState
	ck          *cockpit

	ov overlay

	sessID int

	hits      *hitBox
	click     lastClick
	settings  client.Settings // the global flags of the `,` overlay
	viewerSeq int
}

type note struct {
	text string
	bad  bool
	id   int
}

// New builds the model.
func New(opts Options) Model {
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	if opts.Context == nil {
		opts.Context = context.Background()
	}
	if opts.LogCap == 0 {
		opts.LogCap = logCap
	}
	m := Model{opts: opts, hits: &hitBox{}, th: opts.Theme, now: opts.Clock(), env: opts.Client.Env(), engineOK: true, screen: scrProjects, settings: opts.Settings}
	m.proj.loading, m.proj.inflight = true, true
	return m
}

// Init starts the first effects: background colour, project resolution, list.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		tea.RequestBackgroundColor,
		resolveCmd(m.opts.Context, m.opts.Client),
		projectsCmd(m.opts.Context, m.opts.Client),
		pingCmd(m.opts.Context, m.opts.Client),
	}
	if !m.opts.NoTick {
		cmds = append(cmds, m.tick(m.tickGen, tickBusy))
	}
	return tea.Batch(cmds...)
}

// Shutdown cancels every running effect. It is safe to call twice.
func (m Model) Shutdown() {
	if m.ov.vw.run != nil {
		m.ov.vw.run.cancel()
	}
	if m.ck != nil {
		m.ck.shutdown()
	}
}

// ───────────────────────────── messages ─────────────────────────────

type tickMsg struct{ gen int }

type (
	resolvedMsg struct{ ref *client.Ref }
	projectsMsg struct {
		list []client.ProjectSummary
		err  error
		took time.Duration
	}
	openedMsg struct {
		ref client.Ref
		err error
		src string
	}
	dirMsg struct {
		path     string
		composes []string
		count    int
		err      error
	}
	armMsg   struct{ id int }
	noteMsg  struct{ id int }
	pingMsg  struct{ err error }
	urlMsg   struct{ err error }
	shellMsg struct{ err error }
)

// The tick redraws the screen: fast while something spins, otherwise once a
// second, which is all the clock and the durations need.
const (
	tickBusy = 250 * time.Millisecond
	tickIdle = time.Second
)

// tick arms the next tick, unless the model runs without one (NoTick: tests deliver ticks themselves).
func (m Model) tick(gen int, d time.Duration) tea.Cmd {
	if m.opts.NoTick {
		return nil
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return tickMsg{gen: gen} })
}

// tickDelay is the wait before the next tick, from what the last frame showed.
func (m Model) tickDelay() time.Duration {
	if m.hits.spinning() {
		return tickBusy
	}
	return tickIdle
}

func resolveCmd(ctx context.Context, c client.Client) tea.Cmd {
	return func() tea.Msg {
		ref, _ := c.Resolve(ctx)
		return resolvedMsg{ref: ref}
	}
}

func projectsCmd(ctx context.Context, c client.Client) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		list, err := c.Projects(ctx)
		return projectsMsg{list: list, err: err, took: time.Since(start)}
	}
}

func openCmd(ctx context.Context, c client.Client, paths []string) tea.Cmd {
	return func() tea.Msg {
		ref, err := c.Open(ctx, paths)
		return openedMsg{ref: ref, err: err, src: paths[0]}
	}
}

func pingCmd(ctx context.Context, c client.Client) tea.Cmd {
	return func() tea.Msg { return pingMsg{err: c.Ping(ctx)} }
}

// ───────────────────────────── update ─────────────────────────────

// Update is pure: it returns the next model and the effects to run. Whatever
// the message, the time it sees is the time it arrived. An input that lands
// while the next tick is an idle one restarts the chain fast, so that the
// spinner of the action it starts turns at once; the idle tick of the old chain
// is dropped on arrival.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.now = m.opts.Clock()
	restart := m.tickSlow && isInput(msg) // only a tick sets tickSlow, and an input is not one
	next, cmd := m.update(msg)
	if nm, ok := next.(Model); ok && restart {
		nm.tickGen++
		nm.tickSlow = false
		return nm, tea.Batch(cmd, nm.tick(nm.tickGen, tickBusy))
	}
	return next, cmd
}

func isInput(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.KeyMsg, tea.MouseMsg, tea.PasteMsg:
		return true
	}
	return false
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.br = m.br.resize(m.width, m.height)
		return m, nil
	case tea.BackgroundColorMsg:
		if !m.th.NoColor {
			ascii := m.th.ASCII
			m.th = NewTheme(msg.IsDark())
			m.th.ASCII = ascii
		}
		return m, nil
	case tickMsg:
		if msg.gen != m.tickGen {
			return m, nil
		}
		return m.onTick()
	case viewerStart:
		return m.onViewerStart(msg)
	case viewerMsg:
		return m.onViewerMsg(msg)
	case previewMsg:
		return m.onPreview(msg), nil
	case noteMsg:
		if m.note.id == msg.id {
			m.note = note{id: msg.id}
		}
		return m, nil
	case pingMsg:
		m.env = m.opts.Client.Env() // the engine's version is known after the first answer
		m.engineOK = msg.err == nil
		return m, nil
	case resolvedMsg:
		return m.onResolved(msg)
	case projectsMsg:
		return m.onProjects(msg)
	case openedMsg:
		return m.onOpened(msg)
	case armMsg:
		if m.ov.kind == ovConfirm && m.ov.cf.id == msg.id {
			m.ov.cf.armed = true
		}
		return m, nil
	case urlMsg:
		if msg.err != nil {
			return m.toast("cannot open the browser: "+firstLine(msg.err.Error()), true)
		}
		return m, nil
	case shellMsg:
		if msg.err != nil {
			return m.toast("shell: "+msg.err.Error(), true)
		}
		return m, nil
	case handoffMsg:
		return m.onHandoff(msg)
	case tea.KeyPressMsg:
		return m.onKey(msg)
	case tea.PasteMsg:
		return m.onPaste(msg)
	case tea.MouseMsg:
		return m.onMouse(msg)
	}
	if m.ck == nil {
		switch s := msg.(type) {
		case sessionMsg:
			s.s.cancel() // the project was left before its session started
			return m, nil
		case opStart:
			s.run.cancel()
			return m, nil
		case watchStart:
			s.run.cancel()
			return m, nil
		}
	}
	if m.ck != nil {
		if mm, cmd, ok := m.ck.update(m, msg); ok {
			return mm, cmd
		}
	}
	// Everything else (directory reads of the file picker, scans) belongs to
	// the browser.
	return m.updateBrowser(msg)
}

func (m Model) onTick() (tea.Model, tea.Cmd) {
	m.spin++
	d := m.tickDelay()
	m.tickSlow = d == tickIdle
	cmds := []tea.Cmd{m.tick(m.tickGen, d)}
	if m.ck != nil {
		cmds = append(cmds, m.ck.onTick(&m)...)
	}
	if m.screen == scrProjects {
		var cmd tea.Cmd
		m, cmd = m.maybePreview()
		cmds = append(cmds, cmd)
		m, cmd = m.maybeRefreshProjects()
		cmds = append(cmds, cmd)
	}
	if m.screen == scrCockpit {
		var cmd tea.Cmd
		m, cmd = m.askInspect()
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

func (m Model) toast(text string, bad bool) (Model, tea.Cmd) {
	m.noteID++
	m.note = note{text: text, bad: bad, id: m.noteID}
	id := m.noteID
	ttl := m.opts.NoteTTL
	if ttl == 0 {
		ttl = noteTTL
	}
	if ttl < 0 {
		return m, nil
	}
	return m, tea.Tick(ttl, func(time.Time) tea.Msg { return noteMsg{id: id} })
}

func (m Model) onResolved(msg resolvedMsg) (tea.Model, tea.Cmd) {
	m.proj.here = msg.ref
	m.proj.resolved = true
	if m.ov.kind != ovNone {
		m.proj.nextAt = m.now // the rows wait for the overlay to close, then the next read places the cursor
		return m, nil
	}
	m.proj = m.proj.rebuild(true)
	return m, nil
}

func (m Model) onProjects(msg projectsMsg) (tea.Model, tea.Cmd) {
	m.proj.inflight = false
	if m.ov.kind != ovNone {
		// a confirmation names a row: the rows wait for the overlay to close
		m.proj.nextAt = m.now
		return m, nil
	}
	m.proj.loading = false
	m.proj.nextAt = m.now.Add(projectsEvery(msg.took))
	if msg.err != nil {
		m.proj.err = msg.err.Error()
		m.engineOK = false
		m.proj = m.proj.rebuild(false)
		return m, nil
	}
	m.engineOK, m.proj.err = true, ""
	m.proj.list = msg.list
	m.proj.fetched = true
	sel, had := m.proj.selected()
	place := !m.proj.placed
	m.proj = m.proj.rebuild(place)
	if had && !place {
		m.proj = m.proj.keep(sel.sum.Ref.Name)
	}
	return m, nil
}

func (m Model) onOpened(msg openedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		return m.toast("cannot open "+filepath.Base(msg.src)+": "+firstLine(msg.err.Error()), true)
	}
	return m.openProject(msg.ref)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// openProject switches to the cockpit of ref.
func (m Model) openProject(ref client.Ref) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	if m.ck != nil {
		cmds = append(cmds, m.ck.stopCmd())
	}
	m.sessID++
	ref.Settings = m.settings
	m.ck = newCockpit(m.opts, ref, m.sessID)
	m.screen = scrCockpit
	m.ov = overlay{}
	cmds = append(cmds, startSessionCmd(m.opts.Context, m.opts.Client, ref, m.sessID, m.opts.Clock().Add(-eventHistory)), snapshotCmd(m.opts.Context, m.opts.Client, ref, m.sessID))
	return m, tea.Batch(cmds...)
}

func (m Model) leaveCockpit() (tea.Model, tea.Cmd) {
	if m.runningOps() > 0 {
		return m.toast("an operation is still running: wait for it, or press q to quit", true)
	}
	var cmd tea.Cmd
	if m.ck != nil {
		cmd = m.ck.stopCmd()
		m.ck = nil
	}
	m.screen = scrProjects
	m.ov = overlay{}
	m.proj.loading, m.proj.inflight = !m.proj.fetched, true
	return m, tea.Batch(cmd, projectsCmd(m.opts.Context, m.opts.Client))
}

// ───────────────────────────── view ─────────────────────────────

// View renders the current screen.
func (m Model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	if m.width == 0 {
		v.Content = "starting…"
		return v
	}
	v.Content = m.render()
	if !m.opts.NoMouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}

func (m Model) render() string {
	reg := &hitReg{}
	frame := m.renderMarked(reg)
	frame, rects := extractHits(frame, reg)
	m.hits.set(rects)
	frame = sanitizeFrame(frame)
	m.hits.setFrame(frame)
	return frame
}

func (m Model) renderMarked(reg *hitReg) string {
	if m.width < minW || m.height < minH {
		r := rend{t: m.th}
		msg := r.bold(m.th.warn, "Terminal too small") + "\n" + r.txt(m.th.sub, sizeMsg(m.width, m.height))
		return placeCenter(msg, m.width, m.height)
	}
	var base string
	dim := m.ov.kind != ovNone
	th := m.th
	if dim && !th.NoColor {
		th = th.dimmed()
	}
	under := reg
	if dim {
		under = nil // an overlay hides what is under it: only it is clickable
	}
	switch m.screen {
	case scrProjects:
		base = m.viewProjects(rend{t: th, reg: under})
	case scrBrowser:
		base = m.viewBrowser(rend{t: th, reg: under})
	case scrCockpit:
		base = m.ck.view(m, rend{t: th, reg: under})
	}
	if dim {
		return splice(base, m.viewOverlay(rend{t: m.th, reg: reg}), m.width, m.height)
	}
	return base
}

// openURLCmd asks the desktop to open url.
func openURLCmd(open func(string) error, url string) tea.Cmd {
	if open == nil {
		open = osOpenURL
	}
	return func() tea.Msg { return urlMsg{err: open(url)} }
}

// osOpenURL opens url the way each OS does.
func osOpenURL(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// armCmd arms the confirmation id once the arming delay has passed.
func (m Model) armCmd(id int) tea.Cmd {
	d := m.opts.ArmDelay
	if d == 0 {
		d = armDelay
	}
	if d < 0 {
		return nil
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return armMsg{id: id} })
}
