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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/logbuf"
)

// activity is one line of the activity timeline.
type activity struct {
	id      int
	at      time.Time
	end     time.Time
	kind    string
	target  string
	state   client.State
	text    string
	pct     int // -1: no progress bar
	cli     string
	running bool
	seen    map[string]bool
	done    int
	n       int // events folded in (history rows)
	// outcome is the last status text of each container the operation touched.
	outcome map[string]string
}

type inspEntry struct {
	in  client.Inspection
	err string
	at  time.Time
}

type session struct {
	id     int
	cancel context.CancelFunc
	ctx    context.Context
	logs   *pump[client.LogLine]
	events *pump[client.Event]
}

type opItem struct {
	upd  *client.OpUpdate
	line *client.LogLine // output of a job
	end  bool
	err  error
	exit int // exit code of a job
	job  bool
}

type opRun struct {
	cancel context.CancelFunc
	ctx    context.Context
	pump   *pump[opItem]
}

// paneID is the section of the project screen the keys act on: the service
// strip, the logs, and the details, which only exist beside the logs when the
// terminal is wide enough to show them (otherwise enter opens them in a popup).
type paneID int

const (
	paneServices paneID = iota
	paneLogs
	paneDetails
)

type watchRun struct {
	cancel context.CancelFunc
	ctx    context.Context
	pump   *pump[client.LogLine]
}

// cockpit is the state of the project screen. It is copied on every update
// (clone), maps and slices are replaced rather than mutated, except the log
// buffer which is a bounded ring shared by design.
type cockpit struct {
	ref     client.Ref
	id      int
	snap    client.Snapshot
	have    bool
	snapErr string
	stale   bool

	started  time.Time // when the cockpit opened: older events are history
	focus    int
	tab      int // active tab of the focus card
	pane     paneID
	scope    map[string]bool
	buf      *logbuf.Buffer
	follow   bool
	skip     int
	query    input
	showTime bool
	wrap     bool
	prob     int

	acts    []activity
	nextAct int
	ops     map[int]*opRun
	watch   *watchRun
	watchOn bool

	sess        *session
	appliedAt   time.Time // last successful up/build/recreate in this session
	refreshing  bool
	refreshDue  bool
	lastRefresh time.Time
	insp        map[string]inspEntry
	seen        map[string]stateAt

	inspAsked map[string]time.Time // when the engine was last asked about a service
	stats     map[string]series    // CPU and memory history by service
	statsBusy bool
	lastStats time.Time
	building  map[string][2]int // build step (done, total) by service, while an operation builds it
}

type stateAt struct {
	st client.State
	at time.Time
}

func newCockpit(opts Options, ref client.Ref, id int) *cockpit {
	return &cockpit{
		ref: ref, id: id, started: opts.Clock(), follow: true, showTime: true, buf: logbuf.New(opts.LogCap),
		scope: map[string]bool{}, ops: map[int]*opRun{}, insp: map[string]inspEntry{}, seen: map[string]stateAt{}, lastRefresh: opts.Clock(),
	}
}

func (c *cockpit) clone() *cockpit { cp := *c; return &cp }

func (c *cockpit) shutdown() {
	if c.sess != nil {
		c.sess.cancel()
	}
	for _, o := range c.ops {
		o.cancel()
	}
	if c.watch != nil {
		c.watch.cancel()
	}
}

func (c *cockpit) stopCmd() tea.Cmd {
	sess, ops, watch := c.sess, maps.Clone(c.ops), c.watch
	return func() tea.Msg {
		if sess != nil {
			sess.cancel()
		}
		for _, o := range ops {
			o.cancel()
		}
		if watch != nil {
			watch.cancel()
		}
		return nil
	}
}

// ───────────────────────────── messages ─────────────────────────────

type (
	sessionMsg  struct{ s *session }
	snapshotMsg struct {
		id   int
		snap client.Snapshot
		err  error
	}
	logsMsg struct {
		b  batch[client.LogLine]
		id int
	}
	eventsMsg struct {
		b  batch[client.Event]
		id int
	}
	opStart struct {
		sess, id int
		run      *opRun
	}
	opMsg struct {
		sess, id int
		b        batch[opItem]
	}
	watchStart struct {
		sess int
		run  *watchRun
	}
	watchMsg struct {
		sess int
		run  *watchRun
		b    batch[client.LogLine]
	}
	inspectMsg struct {
		sess    int
		service string
		in      client.Inspection
		err     error
	}
)

func startSessionCmd(root context.Context, cl client.Client, ref client.Ref, id int, since time.Time) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(root)
		s := &session{id: id, ctx: ctx, cancel: cancel}
		s.logs = startPump(ctx, func(ctx context.Context, emit func(client.LogLine)) {
			_ = cl.Logs(ctx, ref, client.LogsOpts{Tail: 200}, emit)
		})
		s.events = startPump(ctx, func(ctx context.Context, emit func(client.Event)) {
			_ = cl.Events(ctx, ref, since, emit)
		})
		return sessionMsg{s: s}
	}
}

func snapshotCmd(ctx context.Context, cl client.Client, ref client.Ref, id int) tea.Cmd {
	return func() tea.Msg {
		snap, err := cl.Snapshot(ctx, ref)
		return snapshotMsg{id: id, snap: snap, err: err}
	}
}

func inspectCmd(root context.Context, cl client.Client, ref client.Ref, id int, service string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(root, inspectDeadline)
		defer cancel()
		in, err := cl.Inspect(ctx, ref, service)
		return inspectMsg{sess: id, service: service, in: in, err: err}
	}
}

func (s *session) waitLogs() tea.Cmd {
	return s.logs.wait(s.ctx, func(b batch[client.LogLine]) tea.Msg { return logsMsg{b: b, id: s.id} })
}

func (s *session) waitEvents() tea.Cmd {
	return s.events.wait(s.ctx, func(b batch[client.Event]) tea.Msg { return eventsMsg{b: b, id: s.id} })
}

// update handles the cockpit's own messages.
func (c *cockpit) update(m Model, msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case sessionMsg:
		if msg.s.id != c.id {
			msg.s.cancel()
			return m, nil, true
		}
		cc := c.clone()
		cc.sess = msg.s
		m.ck = cc
		return m, tea.Batch(msg.s.waitLogs(), msg.s.waitEvents()), true
	case snapshotMsg:
		if msg.id != c.id {
			return m, nil, true
		}
		mm, cmd := m.onSnapshot(msg)
		return mm, cmd, true
	case logsMsg:
		if msg.id != c.id {
			return m, nil, true
		}
		cc := c.clone()
		cc.addLogs(msg.b.items)
		if msg.b.crash != "" {
			cc.addNote(m.now, "", "✗ the log stream crashed and stopped: "+msg.b.crash)
		}
		m.ck = cc
		if msg.b.done {
			return m, nil, true
		}
		return m, cc.sess.waitLogs(), true
	case eventsMsg:
		if msg.id != c.id {
			return m, nil, true
		}
		cc := c.clone()
		cc.onEvents(m.opts.Clock(), msg.b.items)
		if msg.b.crash != "" {
			cc.addNote(m.now, "", "✗ the event stream crashed and stopped: "+msg.b.crash)
		}
		m.ck = cc
		if msg.b.done {
			return m, nil, true
		}
		return m, cc.sess.waitEvents(), true
	case opStart:
		mm := m.onOpStart(msg)
		if mm.ck == nil || msg.sess != mm.ck.id {
			return mm, nil, true
		}
		return mm, mm.opWait(msg.sess, msg.id), true
	case opMsg:
		mm, cmd := m.onOp(msg)
		return mm, cmd, true
	case watchStart:
		if msg.sess != c.id || !c.watchOn {
			msg.run.cancel() // watch was switched off (or the project left) while it started
			return m, nil, true
		}
		cc := c.clone()
		if cc.watch != nil {
			cc.watch.cancel() // an older start that arrived late
		}
		cc.watch = msg.run
		m.ck = cc
		return m, msg.run.wait(msg.sess), true
	case watchMsg:
		mm, cmd := m.onWatch(msg)
		return mm, cmd, true
	case statsMsg:
		return c.onStatsMsg(m, msg), nil, true
	case inspectMsg:
		if msg.sess != c.id {
			return m, nil, true
		}
		cc := c.clone()
		cc.insp = maps.Clone(cc.insp)
		e := inspEntry{in: msg.in, at: m.now}
		if msg.err != nil {
			e.err = firstLine(msg.err.Error())
		}
		cc.insp[msg.service] = e
		m.ck = cc
		return m, nil, true
	}
	return m, nil, false
}

func (m Model) onSnapshot(msg snapshotMsg) (Model, tea.Cmd) {
	c := m.ck.clone()
	c.refreshing = false
	c.lastRefresh = m.now
	if msg.err != nil {
		c.stale = true
		c.snapErr = firstLine(msg.err.Error())
		m.ck = c
		m.engineOK = false
		return m, nil
	}
	if c.stale {
		m.engineOK = true
		c.stale = false
	}
	c.snapErr = ""
	first := !c.have
	if msg.snap.Ref.Name != "" && msg.snap.Ref.Problem == "" && c.ref.Problem != "" {
		c.ref = msg.snap.Ref // the broken compose file was fixed
	}
	c.snap, c.have = msg.snap, true
	seen := make(map[string]stateAt, len(c.snap.Services))
	for _, svc := range c.snap.Services {
		st := svc.State()
		switch old, ok := c.seen[svc.Name]; {
		case ok && old.st == st:
			seen[svc.Name] = old
		case first:
			seen[svc.Name] = stateAt{st: st} // observed already in this state: since when is unknown
		default:
			seen[svc.Name] = stateAt{st: st, at: m.now}
		}
	}
	c.seen = seen
	c.focus = min(c.focus, max(len(c.snap.Services)-1, 0))
	if len(c.scope) > 0 {
		sc := map[string]bool{}
		for name := range c.scope {
			if _, ok := c.snap.Service(name); ok {
				sc[name] = true
			}
		}
		c.scope = sc
	}
	c.prob = min(c.prob, max(len(problemsOf(c.snap))-1, 0))
	m.ck = c
	return m.askInspect()
}

// What the engine is asked about, and when. The inspection feeds the Health and
// Inspect tabs, the probe log of the diagnosis and the "restarts" of a card:
// it is read for the focused service and for the one of an open card or
// diagnosis, again every inspectEvery while it is on screen. A call that does not answer
// is given up after inspectDeadline, and the screen says so after
// inspectPatience instead of reading for ever.
const (
	inspectEvery    = 4 * time.Second
	inspectPatience = 8 * time.Second
	inspectDeadline = 10 * time.Second
	// at most this many questions are out at once, whatever the focus does
	inspectMaxInFlight = 3
)

// inspectTargets are the services whose inspection is on screen or about to be.
func (m Model) inspectTargets() []string {
	c := m.ck
	var out []string
	add := func(n string) {
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if c.have && c.focus < len(c.snap.Services) {
		add(c.snap.Services[c.focus].Name) // the focus card shows its probe log whatever its state
	}
	if m.ov.kind == ovCard || m.ov.kind == ovDiag {
		add(m.ov.service)
	}
	return out
}

// askInspect asks the engine about what is on screen and is due.
func (m Model) askInspect() (Model, tea.Cmd) {
	if m.ck == nil || m.screen != scrCockpit || !m.ck.have || m.ck.stale {
		return m, nil
	}
	c := m.ck
	var cc *cockpit
	var cmds []tea.Cmd
	inFlight := 0
	for n, asked := range c.inspAsked {
		if e, ok := c.insp[n]; (!ok || e.at.Before(asked)) && m.now.Sub(asked) < inspectDeadline {
			inFlight++
		}
	}
	for _, n := range m.inspectTargets() {
		if inFlight >= inspectMaxInFlight {
			break
		}
		asked, wasAsked := c.inspAsked[n]
		e, answered := c.insp[n]
		switch {
		case wasAsked && (!answered || e.at.Before(asked)):
			continue // the question is still out
		case answered && m.now.Sub(e.at) < inspectEvery:
			continue
		}
		if cc == nil {
			cc = c.clone()
			cc.inspAsked = maps.Clone(c.inspAsked)
			if cc.inspAsked == nil {
				cc.inspAsked = map[string]time.Time{}
			}
		}
		cc.inspAsked[n] = m.now
		inFlight++
		cmds = append(cmds, inspectCmd(m.opts.Context, m.opts.Client, c.ref, c.id, n))
	}
	if cc != nil {
		m.ck = cc
	}
	return m, tea.Batch(cmds...)
}

// waiting says that the engine has been asked about a service for too long.
func (c *cockpit) waitedTooLong(m Model, name string) bool {
	t, ok := c.inspAsked[name]
	return ok && m.now.Sub(t) >= inspectPatience
}

// reading is the line shown while an inspection is awaited.
func (c *cockpit) reading(m Model, r rend, name, what string) string {
	t := r.t
	if c.stale {
		return r.sp(1) + r.txt(t.warn, "engine unreachable — what was read last is shown, nothing new can be")
	}
	if c.waitedTooLong(m, name) {
		return r.sp(1) + r.txt(t.warn, "the engine did not answer in "+since(m.now.Sub(c.inspAsked[name]))+" — giving up at "+since(inspectDeadline))
	}
	return r.sp(1) + r.txt(t.muted, what+" "+t.glyph(client.StateBuilding, m.spin))
}

func (c *cockpit) matches(l logbuf.Line) bool { return c.filter().Matches(l) }

// maxLine bounds the memory of one stored log line.
const maxLine = 8192

func clip(s string) string {
	if len(s) > maxLine {
		return strings.ToValidUTF8(s[:maxLine], "") + "…"
	}
	return s
}

func (c *cockpit) addLogs(lines []client.LogLine) {
	if len(lines) == 0 {
		return
	}
	ls := make([]logbuf.Line, 0, len(lines))
	fresh := 0
	for _, l := range lines {
		bl := logbuf.Line{Time: l.Time, Service: l.Service, Replica: l.Replica, Text: clip(cleanLine(l.Text)), Stderr: l.Stderr, Note: l.Note}
		ls = append(ls, bl)
		if c.matches(bl) {
			fresh++
		}
	}
	c.buf.Add(ls...)
	if !c.follow {
		c.skip += fresh
	}
}

func (c *cockpit) addNote(at time.Time, service, text string) {
	c.buf.Add(logbuf.Line{Time: at, Service: service, Text: text, Note: true})
	if !c.follow && c.matches(logbuf.Line{Service: service, Note: true}) {
		c.skip++
	}
}

func (c *cockpit) addActivity(a activity) {
	c.nextAct++
	a.id = c.nextAct
	if a.pct == 0 && !a.running {
		a.pct = -1
	}
	c.acts = append([]activity{a}, c.acts...)
	if len(c.acts) > 200 {
		c.acts = c.acts[:200]
	}
}

// setActivity applies f to the activity with the given id, on a copy.
func (c *cockpit) setActivity(id int, f func(a *activity)) {
	c.acts = slices.Clone(c.acts)
	for i := range c.acts {
		if c.acts[i].id == id {
			f(&c.acts[i])
			return
		}
	}
}

// eventHistory is how far back the engine is asked for events when the cockpit
// opens: the activity panel starts with what happened, not with nothing.
const (
	eventHistory = 30 * time.Minute
	historySkew  = 2 * time.Second
)

// onHistory folds in an event of before the cockpit opened: an activity row
// only, no log note, no refresh. Starts within 3 s of each other are one row.
func (c *cockpit) onHistory(e client.Event) {
	switch {
	case e.Action == "start":
		if c.startsMergeWith(e) {
			a := c.acts[0]
			if !strings.Contains(", "+a.target+",", ", "+e.Service+",") {
				a.target += ", " + e.Service
			}
			a.end, a.n = e.Time, a.n+1
			a.text = fmt.Sprintf("started %d containers", a.n)
			c.acts = slices.Clone(c.acts)
			c.acts[0] = a
			return
		}
		c.addActivity(activity{at: e.Time, end: e.Time, kind: "start", target: e.Service, state: client.StateHealthy, text: "started 1 container", pct: -1, n: 1})
	case e.Action == "health_status: unhealthy":
		c.pushEventActivity(e, "health", client.StateUnhealthy, e.Service+" unhealthy", "")
	case e.Action == "health_status: healthy":
		c.pushEventActivity(e, "health", client.StateHealthy, e.Service+" healthy", "")
	case e.Action == "die" && failedExit(e.ExitCode):
		c.pushEventActivity(e, "exit", client.StateFailed, fmt.Sprintf("%s exited with code %s", e.Service, e.ExitCode), "")
	}
}

// startsMergeWith tells whether a history start joins the newest row: a row of
// starts that is no operation, at most 3 s older than the event.
func (c *cockpit) startsMergeWith(e client.Event) bool {
	if len(c.acts) == 0 || c.acts[0].kind != "start" || c.acts[0].running {
		return false
	}
	d := e.Time.Sub(c.acts[0].end)
	return d >= 0 && d < 3*time.Second
}

func (c *cockpit) onEvents(now time.Time, evs []client.Event) {
	for _, e := range evs {
		// older than the cockpit is history; a small tolerance keeps live events of a
		// remote daemon whose clock runs a little behind from being taken for history
		if !e.Time.IsZero() && e.Time.Before(c.started.Add(-historySkew)) {
			c.onHistory(e)
			continue
		}
		c.refreshDue = true
		switch {
		case e.Action == "health_status: unhealthy":
			c.pushEventActivity(e, "health", client.StateUnhealthy, e.Service+" unhealthy", "! why")
		case e.Action == "health_status: healthy":
			c.pushEventActivity(e, "health", client.StateHealthy, e.Service+" healthy", "")
		case e.Action == "oom":
			c.pushEventActivity(e, "oom", client.StateFailed, e.Service+" killed: out of memory", "! why")
			c.addNote(e.Time, e.Service, "restarted/killed: OOM")
		case e.Action == "die" && failedExit(e.ExitCode) && !c.opRunning():
			c.pushEventActivity(e, "exit", client.StateFailed, fmt.Sprintf("%s exited with code %s", e.Service, e.ExitCode), "! why")
			c.addNote(e.Time, e.Service, "exited with code "+e.ExitCode)
		}
	}
	_ = now
}

// failedExit tells an exit code that is a failure: 0 is success and 143 is a
// SIGTERM, which is how a stop ends a container.
func failedExit(code string) bool { return code != "" && code != "0" && code != "143" }

func (c *cockpit) opRunning() bool {
	for _, a := range c.acts {
		if a.running {
			return true
		}
	}
	return false
}

func (c *cockpit) pushEventActivity(e client.Event, kind string, st client.State, text, cli string) {
	if len(c.acts) > 0 && c.acts[0].kind == kind && c.acts[0].text == text {
		return
	}
	at := e.Time
	if at.IsZero() {
		at = time.Now()
	}
	c.addActivity(activity{at: at, end: at, kind: kind, target: e.Service, state: st, text: text, pct: -1, cli: cli})
}

func (c *cockpit) onTick(m *Model) []tea.Cmd {
	var cmds []tea.Cmd
	due := c.refreshDue && m.now.Sub(c.lastRefresh) >= 300*time.Millisecond
	if c.stale {
		due = m.now.Sub(c.lastRefresh) >= 3*time.Second
	}
	periodic := m.now.Sub(c.lastRefresh) >= 5*time.Second
	if (due || periodic) && !c.refreshing {
		cc := c.clone()
		cc.refreshing, cc.refreshDue, cc.lastRefresh = true, false, m.now
		m.ck = cc
		cmds = append(cmds, snapshotCmd(m.opts.Context, m.opts.Client, c.ref, c.id))
	}
	return append(cmds, m.ck.maybePollStats(m)...)
}

// ───────────────────────────── operations ─────────────────────────────

// needsModel tells the operations that read the compose file; the others work
// from the containers alone.
func needsModel(k client.OpKind) bool {
	switch k {
	case client.OpUp, client.OpBuild, client.OpRecreate, client.OpPull, client.OpWatch:
		return true
	}
	return false
}

func opTarget(act client.Action) string {
	if len(act.Services) == 0 {
		return "all"
	}
	return strings.Join(act.Services, ", ")
}

func (m Model) mutable() (string, bool) {
	switch {
	case m.opts.ReadOnly:
		return "read-only mode: actions that change the project are disabled", false
	case m.ck != nil && m.ck.stale:
		return "engine unreachable: actions are disabled until it answers again", false
	}
	return "", true
}

// runAction starts an operation and records it in the activity timeline.
func (m Model) runAction(act client.Action) (Model, tea.Cmd) {
	if why, ok := m.mutable(); !ok {
		mm, cmd := m.toast(why, true)
		return mm, cmd
	}
	dry := m.settings.DryRun && act.Kind != client.OpWatch && act.Kind != client.OpRun
	if m.ck == nil || dry {
		// no cockpit (the project list), or the SDK would print its dry-run report on the terminal (G7/G28): run the classic command
		argv := act.Argv()
		return m.openViewer(client.Action{Command: argv[0], Args: argv[1:]}, !dry)
	}
	if needsModel(act.Kind) && m.ck.loadProblem() != "" && !m.ck.snap.Loaded {
		return m.toast("the compose file is invalid: "+firstLine(m.ck.loadProblem()), true)
	}
	c := m.ck.clone()
	c.addActivity(activity{at: m.now, kind: string(act.Kind), target: opTarget(act), state: client.StateBuilding, text: "starting…", pct: -1, cli: act.CLI(c.ref), running: true, seen: map[string]bool{}})
	id := c.nextAct
	m.ck = c
	root, cl, ref, sid := m.opts.Context, m.opts.Client, c.ref, c.id
	return m, func() tea.Msg {
		ctx, cancel := context.WithCancel(root)
		p := startPump(ctx, func(ctx context.Context, emit func(opItem)) {
			err := cl.Run(ctx, ref, act, func(u client.OpUpdate) { emit(opItem{upd: &u}) })
			emit(opItem{end: true, err: err})
		})
		return opStart{sess: sid, id: id, run: &opRun{cancel: cancel, ctx: ctx, pump: p}}
	}
}

func (m Model) onOpStart(msg opStart) Model {
	if m.ck == nil || msg.sess != m.ck.id {
		msg.run.cancel()
		return m
	}
	c := m.ck.clone()
	c.ops = maps.Clone(c.ops)
	c.ops[msg.id] = msg.run
	m.ck = c
	return m
}

func (m Model) opWait(sess, id int) tea.Cmd {
	run := m.ck.ops[id]
	if run == nil {
		return nil
	}
	return run.pump.wait(run.ctx, func(b batch[opItem]) tea.Msg { return opMsg{sess: sess, id: id, b: b} })
}

func (m Model) onOp(msg opMsg) (Model, tea.Cmd) {
	if m.ck == nil || msg.sess != m.ck.id {
		return m, nil
	}
	c := m.ck.clone()
	now := m.opts.Clock()
	finished := msg.b.done
	var failure error
	var jobLines []client.LogLine
	isJob, exit := false, 0
	c.setActivity(msg.id, func(a *activity) {
		for _, it := range msg.b.items {
			switch {
			case it.end:
				finished, failure, isJob, exit = true, it.err, it.job, it.exit
			case it.line != nil:
				jobLines = append(jobLines, *it.line)
			case it.upd != nil:
				a.progress(*it.upd)
				c.noteBuildStep(it.upd.Resource == "build", it.upd.Text, c.buildOwner(a.target))
			}
		}
	})
	c.addLogs(jobLines)
	if finished && failure == nil && msg.b.crash != "" {
		failure = fmt.Errorf("the operation crashed: %s", msg.b.crash)
	}
	if finished {
		actKind := ""
		c.setActivity(msg.id, func(a *activity) {
			if !a.running {
				return
			}
			actKind = a.kind
			a.running, a.end, a.pct = false, now, -1
			switch {
			case failure != nil:
				a.state, a.text = client.StateFailed, firstLine(failure.Error())
				a.cli = "! why"
			case isJob && exit != 0:
				a.state, a.text = client.StateFailed, fmt.Sprintf("exited with code %d after %s", exit, since(now.Sub(a.at)))
				a.cli = "! why"
			case isJob:
				a.state, a.text = client.StateDone, "exit 0 after "+since(now.Sub(a.at))
			default:
				a.state, a.text = client.StateHealthy, doneText(*a, now)
				if needsModel(client.OpKind(a.kind)) {
					c.appliedAt = now
				}
			}
		})
		if failure != nil {
			c.noteFailure(now, failure, pullsImages(client.OpKind(actKind)))
		}
		c.ops = maps.Clone(c.ops)
		delete(c.ops, msg.id)
		c.building = nil
		c.refreshDue = true
		m.ck = c
		return m, nil
	}
	m.ck = c
	return m, m.opWait(msg.sess, msg.id)
}

// progress folds an operation update in: the percentage is the share of
// resources reported done among those seen so far.
func (a *activity) progress(u client.OpUpdate) {
	a.seen = cloneSet(a.seen)
	if strings.HasPrefix(u.Resource, "Container ") && u.Status == "done" {
		a.outcome = maps.Clone(a.outcome)
		if a.outcome == nil {
			a.outcome = map[string]string{}
		}
		a.outcome[u.Resource] = u.Text
	}
	if u.Resource != "" {
		if _, ok := a.seen[u.Resource]; !ok {
			a.seen[u.Resource] = false
		}
		if u.Status == "done" && !a.seen[u.Resource] {
			a.seen[u.Resource] = true
			a.done++
		}
	}
	if u.Text != "" {
		a.text = strings.TrimSpace(u.Resource + " " + u.Text)
	}
	if mm := buildLine.FindStringSubmatch(u.Text); u.Resource == "build" && mm != nil {
		i, n := parseStep(mm[1], mm[2])
		if n > 0 {
			a.pct = i * 100 / n
		}
		return
	}
	if n := len(a.seen); n > 0 {
		a.pct = a.done * 100 / n
	}
}

// noteBuildStep records the step the builder is at for a service, from its
// plain output ("#7 [web 4/9] RUN npm ci"), so that the tile can say "building 4/9".
func (c *cockpit) noteBuildStep(isBuild bool, text, owner string) {
	if !isBuild {
		return
	}
	mm := buildService.FindStringSubmatch(text)
	if mm == nil {
		return
	}
	i, n := parseStep(mm[2], mm[3])
	if n == 0 {
		return
	}
	c.building = maps.Clone(c.building)
	if c.building == nil {
		c.building = map[string][2]int{}
	}
	name := mm[1]
	if name == "" { // a single-stage build prints "[ 5/13]": the service is the one being built
		name = owner
	}
	if name != "" {
		c.building[name] = [2]int{i, n}
	}
}

// buildOwner is the service a nameless build step belongs to: the target of
// the operation when it is one service, else the only service of the project
// that has a build section, else nobody (parallel builds cannot be told apart).
func (c *cockpit) buildOwner(target string) string {
	if s, ok := c.snap.Service(target); ok && s.Built {
		return target
	}
	owner := ""
	for _, s := range c.snap.Services {
		if s.Built {
			if owner != "" {
				return ""
			}
			owner = s.Name
		}
	}
	return owner
}

// noteFailure writes the whole error into the log canvas, where it can be
// read and scrolled; the activity line only has room for its first line.
func (c *cockpit) noteFailure(now time.Time, err error, pulls bool) {
	var lines []string
	for _, l := range strings.Split(err.Error(), "\n") {
		lines = append(lines, wrapText(l, 88)...)
	}
	for i, l := range lines {
		if i >= 12 {
			c.addNote(now, "", fmt.Sprintf("… %d more lines", len(lines)-i))
			break
		}
		c.addNote(now, "", "✗ "+l)
	}
	if !pulls {
		return
	}
	for _, h := range pullFailureHints(err.Error()) {
		for i, l := range wrapText(h, 70) {
			lead := "→ "
			if i > 0 {
				lead = "  "
			}
			c.addNote(now, "", lead+l)
		}
	}
}

// pullsImages tells the operations that fetch images.
func pullsImages(k client.OpKind) bool {
	return k == client.OpUp || k == client.OpBuild || k == client.OpRecreate || k == client.OpPull
}

var pullErrorMarks = []string{
	"pull access denied", "manifest unknown", "manifest for", "requested access to the resource is denied",
	"repository does not exist", "failed to resolve reference", "unauthorized",
}

var pullImage = regexp.MustCompile(`(?i)(?:pull access denied for |failed to resolve reference |manifest for )"?([^\s,"]+)`)

// pullFailureHints turns the engine's pull errors into what can be done:
// the error alone ("pull access denied … may require authorization") does not say.
func pullFailureHints(msg string) []string {
	low := strings.ToLower(msg)
	if strings.Contains(low, "failed to solve") {
		return nil // a build error, even when it is about a base image
	}
	found := false
	for _, s := range pullErrorMarks {
		found = found || strings.Contains(low, s)
	}
	if !found {
		return nil
	}
	img := "the image"
	if m := pullImage.FindStringSubmatch(msg); m != nil {
		img = strings.TrimSuffix(m[1], ":")
	}
	return []string{
		img + " cannot be pulled: unknown on the registry, private, or the registry is unreachable.",
		"Built by this project (build: section)? b picks the services to build from source — a marks all.",
		"Private registry? docker login <registry>, then U. Offline? u → p sets the pull policy (never = local images only).",
	}
}

// outcomeSummary says what an operation did to the containers: "recreated 2 · started 1 · unchanged 5".
func outcomeSummary(outcome map[string]string) string {
	order := []struct{ text, label string }{
		{"Recreated", "recreated"},
		{"Created", "created"},
		{"Started", "started"},
		{"Restarted", "restarted"},
		{"Stopped", "stopped"},
		{"Killed", "killed"},
		{"Removed", "removed"},
		{"Paused", "paused"},
		{"Running", "unchanged"},
		{"Healthy", "unchanged"},
	}
	counts := map[string]int{}
	for _, text := range outcome {
		for _, o := range order {
			if text == o.text {
				counts[o.label]++
			}
		}
	}
	var parts []string
	for _, label := range []string{"recreated", "created", "started", "restarted", "stopped", "killed", "removed", "paused", "unchanged"} {
		if n := counts[label]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", label, n))
		}
	}
	return strings.Join(parts, " · ")
}

func doneText(a activity, now time.Time) string {
	if s := outcomeSummary(a.outcome); s != "" {
		return s + " · " + since(now.Sub(a.at))
	}
	n := len(a.seen)
	if n > 0 {
		return fmt.Sprintf("done in %s · %d resources", since(now.Sub(a.at)), n)
	}
	return "done in " + since(now.Sub(a.at))
}

func (m Model) runningOps() int {
	n := 0
	if m.ov.vw.running && m.ov.vw.mutating {
		n++ // a command that changes the project, still running in the viewer
	}
	if m.ck == nil {
		return n
	}
	for _, a := range m.ck.acts {
		if a.running && a.kind != "watch" { // watch is a mode, not an operation to wait for
			n++
		}
	}
	return n
}

// runJobs runs declared jobs to completion, one activity each, output in the logs.
func (m Model) runJobs(names []string) (Model, tea.Cmd) {
	if why, ok := m.mutable(); !ok {
		return m.toast(why, true)
	}
	var cmds []tea.Cmd
	for _, name := range names {
		c := m.ck.clone()
		act := client.Action{Kind: client.OpRun, Services: []string{name}}
		c.addActivity(activity{at: m.now, kind: "job", target: name, state: client.StateBuilding, text: "running…", pct: -1, cli: act.CLI(c.ref), running: true, seen: map[string]bool{}})
		id := c.nextAct
		m.ck = c
		root, cl, ref, sid, job := m.opts.Context, m.opts.Client, c.ref, c.id, name
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithCancel(root)
			p := startPump(ctx, func(ctx context.Context, emit func(opItem)) {
				exit, err := cl.RunJob(ctx, ref, job, func(l client.LogLine) { emit(opItem{line: &l}) })
				emit(opItem{end: true, err: err, exit: exit, job: true})
			})
			return opStart{sess: sid, id: id, run: &opRun{cancel: cancel, ctx: ctx, pump: p}}
		})
	}
	return m, tea.Batch(cmds...)
}

// toggleWatch starts or stops watch mode.
func (m Model) toggleWatch() (Model, tea.Cmd) {
	c := m.ck
	if c.watchOn {
		cc := c.clone()
		cc.watchOn = false
		cc.endWatch(m.now)
		w := cc.watch
		cc.watch = nil
		cc.addActivity(activity{at: m.now, end: m.now, kind: "watch", target: "all", state: client.StateExited, text: "stopped watching (the stack keeps running)", pct: -1, cli: ""})
		m.ck = cc
		return m, func() tea.Msg {
			if w != nil {
				w.cancel()
			}
			return nil
		}
	}
	if why, ok := m.mutable(); !ok {
		return m.toast(why, true)
	}
	if m.settings.DryRun {
		return m.toast("watch cannot run under --dry-run: it syncs files and rebuilds for real (turn dry-run off in ,)", true)
	}
	if p := c.loadProblem(); p != "" && !c.snap.Loaded {
		return m.toast("watch needs a valid compose file: "+firstLine(p), true)
	}
	if !c.ref.HasModel() && c.ref.Name != "" && len(c.snap.Services) > 0 && !c.snap.Loaded {
		return m.toast("watch needs the compose file: this project is known by its containers only", true)
	}
	cc := c.clone()
	cc.watchOn = true
	cc.addActivity(activity{at: m.now, kind: "watch", target: "all", state: client.StateBuilding, text: "starting watch…", pct: -1, cli: client.Action{Kind: client.OpWatch}.CLI(c.ref), running: true})
	m.ck = cc
	root, cl, ref, sid := m.opts.Context, m.opts.Client, c.ref, c.id
	return m, func() tea.Msg {
		ctx, cancel := context.WithCancel(root)
		p := startPump(ctx, func(ctx context.Context, emit func(client.LogLine)) {
			if err := cl.Watch(ctx, ref, emit); err != nil && ctx.Err() == nil {
				emit(client.LogLine{Time: time.Now(), Text: "Watch disabled with errors: " + firstLine(err.Error()), Note: true})
			}
		})
		return watchStart{sess: sid, run: &watchRun{cancel: cancel, ctx: ctx, pump: p}}
	}
}

// parseStep reads the "i/n" digits captured by buildLine and buildStep.
func parseStep(a, b string) (i, n int) {
	i, _ = strconv.Atoi(a)
	n, _ = strconv.Atoi(b)
	return i, n
}

// buildLine matches the step counter of the builder's plain output: "#7 [web 4/9] RUN npm ci".
var buildLine = regexp.MustCompile(`\[[^\]]*?(\d+)/(\d+)\]`)

// buildService adds the service to buildLine: "[web 4/9]" or "[web build 6/9]".
var buildService = regexp.MustCompile(`\[([^\s\]]*)(?: [^\s\]]+)* ?(\d+)/(\d+)\]`)

var buildStep = regexp.MustCompile(`\[(\S+) build (\d+)/(\d+)\]`)

func (m Model) onWatch(msg watchMsg) (Model, tea.Cmd) {
	if m.ck == nil || msg.sess != m.ck.id || m.ck.watch != msg.run {
		return m, nil // a batch of a watch that was switched off
	}
	c := m.ck.clone()
	for _, l := range msg.b.items {
		text := strings.TrimSpace(l.Text)
		ev := parseWatch(text)
		now := l.Time
		if now.IsZero() {
			now = m.now
		}
		switch ev.kind {
		case "enabled":
			c.setWatchActivity(func(a *activity) {
				a.running, a.state, a.text, a.end = false, client.StateHealthy, "watching "+watchTargets(c.snap), now
			})
		case "disabled":
			c.watchOn = false
			c.endWatch(now)
			c.addNote(now, "", text)
		case "sync":
			c.addNote(now, ev.service, "watch: synced "+ev.service)
			c.addActivity(activity{at: now, end: now, kind: "watch", target: ev.service, state: client.StateHealthy, text: "synced after a change", pct: -1})
		case "rebuild":
			c.addNote(now, ev.service, "watch: rebuilding "+ev.service)
			c.addActivity(activity{at: now, kind: "watch", target: ev.service, state: client.StateBuilding, text: "rebuilding", pct: 0, running: true, cli: "docker compose up -d --build " + ev.service})
		case "built":
			c.finishRebuild(now, client.StateHealthy, "rebuilt")
		case "failed":
			c.finishRebuild(now, client.StateFailed, text)
			c.addNote(now, ev.service, text)
		default:
			if mm := buildStep.FindStringSubmatch(text); mm != nil {
				i, n := parseStep(mm[2], mm[3])
				c.progressRebuild(text, i, n)
			}
		}
	}
	if msg.b.done {
		c.watchOn = false
		c.endWatch(m.now)
		c.watch = nil
		m.ck = c
		return m, nil
	}
	m.ck = c
	return m, msg.run.wait(msg.sess)
}

// endWatch finishes every watch activity still shown as running.
func (c *cockpit) endWatch(now time.Time) {
	c.acts = slices.Clone(c.acts)
	for i := range c.acts {
		if a := &c.acts[i]; a.kind == "watch" && a.running {
			a.running, a.end, a.pct, a.state = false, now, -1, client.StateExited
		}
	}
}

func (w *watchRun) wait(sess int) tea.Cmd {
	return w.pump.wait(w.ctx, func(b batch[client.LogLine]) tea.Msg { return watchMsg{sess: sess, run: w, b: b} })
}

func watchTargets(s client.Snapshot) string {
	var out []string
	for _, svc := range s.Services {
		if len(svc.Watch) > 0 {
			out = append(out, svc.Name)
		}
	}
	if len(out) == 0 {
		return "no service declares develop.watch"
	}
	return strings.Join(out, ", ")
}

func (c *cockpit) setWatchActivity(f func(a *activity)) {
	c.acts = slices.Clone(c.acts)
	for i := range c.acts {
		if c.acts[i].kind == "watch" && c.acts[i].running && c.acts[i].target == "all" {
			f(&c.acts[i])
			return
		}
	}
}

func (c *cockpit) finishRebuild(now time.Time, st client.State, text string) {
	c.acts = slices.Clone(c.acts)
	for i := range c.acts {
		if c.acts[i].kind == "watch" && c.acts[i].running && c.acts[i].target != "all" {
			a := &c.acts[i]
			a.running, a.state, a.text, a.end, a.pct = false, st, text, now, -1
			return
		}
	}
}

func (c *cockpit) progressRebuild(text string, i, n int) {
	c.acts = slices.Clone(c.acts)
	for k := range c.acts {
		if c.acts[k].kind == "watch" && c.acts[k].running && c.acts[k].target != "all" && n > 0 {
			c.acts[k].pct = i * 100 / n
			c.acts[k].text = text
			return
		}
	}
}

// wrapText breaks s at spaces into lines of at most width cells (long words are kept whole).
func wrapText(s string, width int) []string {
	var out []string
	cur := ""
	for _, word := range strings.Fields(s) {
		switch {
		case cur == "":
			cur = word
		case len([]rune(cur))+1+len([]rune(word)) <= width:
			cur += " " + word
		default:
			out = append(out, cur)
			cur = word
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func (c *cockpit) onStatsMsg(m Model, msg statsMsg) Model {
	if msg.sess != c.id {
		return m
	}
	return c.onStats(m, msg)
}
