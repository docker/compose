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
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The output viewer: a classic command (ps, config, logs…) runs in the
// project's directory and its output is shown in a scrollable, searchable
// overlay. Closing it cancels the command (SIGINT, like ctrl+c would).

const viewerMaxLines = 20000

type viewerItem struct {
	line string
	end  bool
	exit int
	err  error
}

type viewerRun struct {
	cancel context.CancelFunc
	ctx    context.Context
	pump   *pump[viewerItem]
}

type (
	viewerStart struct {
		id  int
		run *viewerRun
	}
	viewerMsg struct {
		id int
		b  batch[viewerItem]
	}
)

type viewerState struct {
	id       int
	ref      client.Ref
	act      client.Action
	cli      string
	mutating bool
	lines    []string
	dropped  int
	top      int // first visible line, when not following
	follow   bool
	running  bool
	exit     int
	failed   string
	started  time.Time
	ended    time.Time
	query    input
	matchAt  int
	wrap     bool
	run      *viewerRun
}

func (m Model) refNow() client.Ref {
	if m.screen == scrCockpit && m.ck != nil {
		return m.ck.ref
	}
	if row, ok := m.proj.selected(); ok {
		r := row.sum.Ref
		r.Settings = m.settings
		return r
	}
	return client.Ref{Settings: m.settings}
}

// openViewer runs act as the classic command and shows its output.
func (m Model) openViewer(act client.Action, mutating bool) (Model, tea.Cmd) {
	ref := m.refNow()
	m.viewerSeq++
	id := m.viewerSeq
	m.ov = overlay{kind: ovViewer, vw: viewerState{
		id: id, ref: ref, act: act, cli: act.CLI(ref), mutating: mutating, follow: true, running: true, started: m.opts.Clock(),
	}}
	return m, startViewerCmd(m.opts.Context, m.opts.Client, ref, act, id)
}

func startViewerCmd(root context.Context, cl client.Client, ref client.Ref, act client.Action, id int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(root)
		p := startPump(ctx, func(ctx context.Context, emit func(viewerItem)) {
			code, err := cl.Output(ctx, ref, act, func(l client.LogLine) { emit(viewerItem{line: l.Text}) })
			emit(viewerItem{end: true, exit: code, err: err})
		})
		return viewerStart{id: id, run: &viewerRun{cancel: cancel, ctx: ctx, pump: p}}
	}
}

func (r *viewerRun) wait(id int) tea.Cmd {
	return r.pump.wait(r.ctx, func(b batch[viewerItem]) tea.Msg { return viewerMsg{id: id, b: b} })
}

func (m Model) onViewerStart(msg viewerStart) (Model, tea.Cmd) {
	if m.ov.kind != ovViewer || m.ov.vw.id != msg.id {
		msg.run.cancel()
		return m, nil
	}
	m.ov.vw.run = msg.run
	return m, msg.run.wait(msg.id)
}

func (m Model) onViewerMsg(msg viewerMsg) (Model, tea.Cmd) {
	if m.ov.kind != ovViewer || m.ov.vw.id != msg.id {
		return m, nil
	}
	v := m.ov.vw
	finished := msg.b.done
	for _, it := range msg.b.items {
		if it.end {
			finished = true
			v.exit = it.exit
			if it.err != nil {
				v.failed = firstLine(it.err.Error())
			}
			continue
		}
		v.lines = append(v.lines, cleanLine(it.line))
	}
	if over := len(v.lines) - viewerMaxLines; over > 0 {
		v.lines, v.dropped = append([]string(nil), v.lines[over:]...), v.dropped+over
		v.top = max(v.top-over, 0)
	}
	if msg.b.crash != "" {
		v.failed, finished = "the command stream crashed: "+msg.b.crash, true
	}
	if !finished {
		m.ov.vw = v
		return m, v.run.wait(v.id)
	}
	v.run.cancel()
	v.running, v.ended = false, m.opts.Clock()
	m.ov.vw = v
	return m.afterViewerCommand(v), nil
}

// afterViewerCommand records a finished mutating command in the activity
// timeline and asks for a fresh snapshot.
func (m Model) afterViewerCommand(v viewerState) Model {
	if !v.mutating || m.ck == nil || m.screen != scrCockpit {
		return m
	}
	c := m.ck.clone()
	st, text := client.StateHealthy, fmt.Sprintf("exit %d · %s", v.exit, since(v.ended.Sub(v.started)))
	if v.exit != 0 || v.failed != "" {
		st = client.StateFailed
		if v.failed != "" {
			text = v.failed
		}
	}
	c.addActivity(activity{at: v.started, end: v.ended, kind: firstWord(v.act.Command), target: strings.Join(v.act.Services, ", "), state: st, text: text, pct: -1, cli: v.cli})
	c.refreshDue = true
	m.ck = c
	return m
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return s
}

func (v viewerState) matches() []int {
	if v.query.val == "" {
		return nil
	}
	q := strings.ToLower(v.query.val)
	var out []int
	for i, l := range v.lines {
		if strings.Contains(strings.ToLower(l), q) {
			out = append(out, i)
		}
	}
	return out
}

func (m Model) keysViewer(k tea.KeyPressMsg) (Model, tea.Cmd) {
	v := m.ov.vw
	h := m.viewerRows()
	if v.query.on {
		switch k.String() {
		case "esc":
			v.query = input{}
		case "enter":
			v.query.on = false
			if ms := v.matches(); len(ms) > 0 {
				v.matchAt, v.follow, v.top = 0, false, max(ms[0]-h/2, 0)
			}
		default:
			v.query = v.query.handle(k)
		}
		m.ov.vw = v
		return m, nil
	}
	maxTop := max(len(v.lines)-h, 0)
	cur := v.top
	if v.follow {
		cur = maxTop
	}
	set := func(top int) {
		v.top = min(max(top, 0), maxTop)
		v.follow = v.top >= maxTop
	}
	switch k.String() {
	case "esc", "q":
		if v.run != nil {
			v.run.cancel()
		}
		m.ov = overlay{}
		if v.running { // closed before the end: the command was interrupted, the activity says so
			v.running, v.ended, v.failed = false, m.opts.Clock(), "interrupted from the viewer"
			m = m.afterViewerCommand(v)
		}
		return m, nil
	case "up", "k":
		set(cur - 1)
	case "down", "j":
		set(cur + 1)
	case "pgup":
		set(cur - h + 1)
	case "pgdown", "space":
		set(cur + h - 1)
	case "g", "home":
		set(0)
	case "G", "end":
		set(maxTop)
	case "/":
		v.query = input{on: true}
	case "n", "N":
		if ms := v.matches(); len(ms) > 0 {
			step := 1
			if k.String() == "N" {
				step = -1
			}
			v.matchAt = (v.matchAt + step + len(ms)) % len(ms)
			v.follow, v.top = false, min(max(ms[v.matchAt]-h/2, 0), maxTop)
		}
	case "w":
		v.wrap = !v.wrap
	case "y":
		m.ov.vw = v
		mm, cmd := m.toast("command copied", false)
		return mm, tea.Batch(cmd, tea.SetClipboard(v.cli))
	case "c":
		m.ov.vw = v
		mm, cmd := m.toast(fmt.Sprintf("%d lines copied", len(v.lines)), false)
		return mm, tea.Batch(cmd, tea.SetClipboard(strings.Join(v.lines, "\n")))
	case "r":
		if v.running {
			return m, nil
		}
		return m.openViewer(v.act, v.mutating)
	}
	m.ov.vw = v
	return m, nil
}

func (m Model) viewerHeight() int {
	return min(min(m.height-2, 60), max(len(m.ov.vw.lines), 6)+5)
}

func (m Model) viewerRows() int { return max(m.viewerHeight()-5, 3) }

// bodyRows are the visible rows of the output from line top, wrapped or cut.
func (v viewerState) bodyRows(p rend, top, h, inner int, ch func(a, b string) string) []string {
	t := p.t
	matches := map[int]bool{}
	for _, i := range v.matches() {
		matches[i] = true
	}
	var body []string
	for i := top; i < len(v.lines) && len(body) < h; i++ {
		line := v.lines[i]
		mark := p.sp(1)
		if matches[i] {
			mark = p.bold(t.accent, ch("▌", "|"))
		}
		parts := []string{line}
		if v.wrap {
			parts = strings.Split(ansi.Wrap(line, inner-2, ""), "\n")
		}
		for j, part := range parts {
			if len(body) >= h {
				break
			}
			lead := mark
			if j > 0 {
				lead = p.sp(1)
			}
			body = append(body, lead+p.txt(t.fg, ansi.Truncate(part, inner-2, ch("…", "~"))))
		}
	}
	return body
}

func (m Model) viewViewer(r rend) string {
	t := r.t
	p := r.with(t.panel)
	v := m.ov.vw
	width, height := min(m.width-4, 200), m.viewerHeight()
	inner := width - 4
	h := height - 5
	maxTop := max(len(v.lines)-h, 0)
	top := v.top
	if v.follow {
		top = maxTop
		if v.wrap { // wrapped lines take several rows: walk back from the end until the rows are used
			rows := 0
			top = len(v.lines)
			for top > 0 {
				n := strings.Count(ansi.Wrap(v.lines[top-1], inner-2, ""), "\n") + 1
				if rows+n > h {
					break
				}
				rows, top = rows+n, top-1
			}
		}
	}
	body := v.bodyRows(p, top, h, inner, t.ch)
	if len(v.lines) == 0 {
		msg := "no output yet…"
		if !v.running {
			msg = "(no output)"
		}
		body = append(body, p.sp(1)+p.txt(t.muted, msg))
	}
	for len(body) < h {
		body = append(body, "")
	}
	status := p.txt(t.sub, t.glyph(client.StateBuilding, m.spin)+" running "+since(m.opts.Clock().Sub(v.started)))
	if !v.running {
		col, txt := t.ok, fmt.Sprintf("exit %d", v.exit)
		if v.exit != 0 || v.failed != "" {
			col = t.err
			if v.failed != "" {
				txt = v.failed
			}
		}
		status = p.bold(col, txt) + p.txt(t.muted, " · "+since(v.ended.Sub(v.started)))
	}
	pos := fmt.Sprintf("%d lines", len(v.lines))
	if v.dropped > 0 {
		pos += fmt.Sprintf(" (+%d dropped)", v.dropped)
	}
	if ms := v.matches(); v.query.val != "" {
		pos += fmt.Sprintf(" · match %d/%d", min(v.matchAt+1, len(ms)), len(ms))
	}
	find := ""
	if v.query.on || v.query.val != "" {
		find = "  " + p.txt(t.fg, "/"+v.query.val) + p.txt(t.accent, m.cursorMark(v.query.on))
	}
	keys := p.footerKeys([][2]string{{"↑↓", "scroll"}, {"/", "find"}, {"n", "next"}, {"w", "wrap"}, {"y", "copy cmd"}, {"c", "copy out"}, {"r", "again"}, {"esc", "close"}})
	body = append(body, "", r.lr(p.sp(1)+status+p.txt(t.muted, "  ·  "+pos)+find, "", inner), keys)
	title := p.txt(t.faint, "$ ") + p.bold(t.fg, ansi.Truncate(v.cli, width-14, t.ch("…", "~")))
	return p.box(title, p.txt(t.muted, "output"), body, width, height, t.accent)
}

// cleanLine makes a line of output safe to draw: no escape sequences, a
// carriage return keeps what was written last (progress lines), tabs are spaces.
func cleanLine(s string) string {
	s = ansi.Strip(s)
	if i := strings.LastIndex(s, "\r"); i >= 0 {
		if rest := s[i+1:]; rest != "" {
			s = rest
		} else {
			s = strings.TrimRight(s[:i], "\r")
		}
	}
	return strings.ReplaceAll(s, "\t", "    ")
}
