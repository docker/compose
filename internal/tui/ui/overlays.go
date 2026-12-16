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
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

type overlayKind int

const (
	ovNone overlayKind = iota
	ovHelp
	ovPicker
	ovUp
	ovPalette
	ovViewer
	ovForm
	ovConfirm
	ovDiag
	ovCard
	ovQuit
)

type pickPurpose int

const (
	pickVerb pickPurpose = iota
	pickScope
)

type pickItem struct {
	name string
	st   client.State
	num  int // 1-based position in the strip, 0 when beyond 9
}

type picker struct {
	purpose pickPurpose
	verb    client.OpKind
	key     string // key that opened it, shown in the title
	title   string
	items   []pickItem
	cursor  int
	filter  string
	marks   map[string]bool
}

type confirm struct {
	id      int
	act     client.Action
	title   string
	lines   []string
	armed   bool
	canVols bool
	canOrph bool
	canImg  bool
	// generic: a command of the form or the palette; it runs as the classic
	// command in the viewer, or in the terminal (handoff)
	vols     []string // the volumes a down --volumes deletes
	generic  bool
	handoff  bool
	mutating bool
	danger   bool
}

type overlay struct {
	kind    overlayKind
	pk      picker
	up      upDialog
	pal     palette
	vw      viewerState
	fm      formState
	cf      confirm
	helpTop int
	service string // diag/card target
}

func (p picker) visible() []pickItem {
	if p.filter == "" {
		return p.items
	}
	q := strings.ToLower(p.filter)
	var out []pickItem
	for _, it := range p.items {
		if strings.Contains(strings.ToLower(it.name), q) {
			out = append(out, it)
		}
	}
	return out
}

// verbs of the cockpit: key → operation, label and grade.
type verbDef struct {
	key     string
	kind    client.OpKind
	label   string
	confirm bool
}

var verbs = []verbDef{
	{"r", client.OpRestart, "restart", false},
	{"s", client.OpStop, "stop", false},
	{"S", client.OpStart, "start", false},
	{"p", client.OpPause, "pause", false},
	{"R", client.OpRecreate, "force-recreate", true},
	{"x", client.OpRemove, "remove stopped containers of", true},
	{"ctrl+k", client.OpKill, "kill", true},
	{"o", opOpen, "open in the browser", false},
}

// opOpen is a UI-only verb: it changes nothing in the project.
const opOpen client.OpKind = "open"

func verbFor(key string) (verbDef, bool) {
	for _, v := range verbs {
		if v.key == key {
			return v, true
		}
	}
	return verbDef{}, false
}

func (m Model) openPicker(v verbDef) (Model, tea.Cmd) {
	if why, ok := m.mutable(); !ok && v.kind != opOpen {
		return m.toast(why, true)
	}
	c := m.ck
	if len(c.snap.Services) == 0 {
		return m.toast("no service to act on yet", true)
	}
	pk := picker{purpose: pickVerb, verb: v.kind, key: v.key, title: v.label + " › which service?", cursor: c.focus, marks: map[string]bool{}}
	if v.kind == client.OpPause {
		if c.focus < len(c.snap.Services) && c.snap.Services[c.focus].State() == client.StatePaused {
			pk.verb, pk.title = client.OpUnpause, "unpause › which service?"
		}
	}
	pk.items = pickItems(c.snap)
	m.ov = overlay{kind: ovPicker, pk: pk}
	return m, nil
}

func pickItems(s client.Snapshot) []pickItem {
	out := make([]pickItem, 0, len(s.Services))
	for i, svc := range s.Services {
		it := pickItem{name: svc.Name, st: svc.State()}
		if i < 9 {
			it.num = i + 1
		}
		out = append(out, it)
	}
	return out
}

func (m Model) openScope() Model {
	c := m.ck
	pk := picker{purpose: pickScope, key: "@", title: "logs scope › which services?", items: pickItems(c.snap), cursor: c.focus, marks: map[string]bool{}}
	for name := range c.scope {
		pk.marks[name] = true
	}
	m.ov = overlay{kind: ovPicker, pk: pk}
	return m
}

func (m Model) keysPicker(k tea.KeyPressMsg) (Model, tea.Cmd) {
	pk := m.ov.pk
	vis := pk.visible()
	s := k.String()
	switch s {
	case "esc":
		m.ov = overlay{}
		return m, nil
	case "up", "ctrl+p":
		pk.cursor = max(pk.cursor-1, 0)
	case "down", "ctrl+n":
		pk.cursor = min(pk.cursor+1, max(len(vis)-1, 0))
	case "space":
		pk = pk.toggleMark(vis)
	case "*", "ctrl+a":
		return m.pickDone(nil, true)
	case "enter":
		if names := pk.chosen(vis); len(names) > 0 {
			return m.pickDone(names, false)
		}
		return m, nil
	case "backspace":
		if r := []rune(pk.filter); len(r) > 0 {
			pk.filter = string(r[:len(r)-1])
			pk.cursor = 0
		}
	default:
		if len(s) == 1 && s[0] >= '1' && s[0] <= '9' && pk.filter == "" {
			if i := int(s[0] - '1'); i < len(pk.items) {
				return m.pickDone([]string{pk.items[i].name}, false)
			}
			return m, nil
		}
		if k.Text != "" {
			pk.filter += k.Text
			pk.cursor = 0
		}
	}
	m.ov.pk = pk
	return m, nil
}

func (p picker) toggleMark(vis []pickItem) picker {
	if p.cursor >= len(vis) {
		return p
	}
	name := vis[p.cursor].name
	marks := cloneSet(p.marks)
	if marks[name] {
		delete(marks, name)
	} else {
		marks[name] = true
	}
	p.marks = marks
	return p
}

// chosen returns the marked services, or the one under the cursor.
func (p picker) chosen(vis []pickItem) []string {
	var names []string
	for _, it := range p.items {
		if p.marks[it.name] {
			names = append(names, it.name)
		}
	}
	if len(names) == 0 && p.cursor < len(vis) {
		names = []string{vis[p.cursor].name}
	}
	return names
}

func cloneSet(s map[string]bool) map[string]bool {
	out := make(map[string]bool, len(s)+1)
	for k, v := range s {
		out[k] = v
	}
	return out
}

// pickDone applies the chosen targets (nil with all = every service).
func (m Model) pickDone(names []string, all bool) (Model, tea.Cmd) {
	pk := m.ov.pk
	m.ov = overlay{}
	if pk.purpose == pickScope {
		c := m.ck.clone()
		c.scope = map[string]bool{}
		if !all {
			for _, n := range names {
				c.scope[n] = true
			}
		}
		c.skip, c.follow = 0, true
		m.ck = c
		return m, nil
	}
	if !all && len(names) == 0 {
		return m, nil
	}
	return m.applyVerb(pk.verb, names)
}

// applyVerb runs a safe verb at once and asks confirmation for the others.
func (m Model) applyVerb(kind client.OpKind, names []string) (Model, tea.Cmd) {
	if kind == opOpen {
		return m.openPort(names)
	}
	for _, n := range names {
		svc, ok := m.ck.snap.Service(n)
		if ok && svc.Job && kind != client.OpRestart && kind != client.OpBuild && kind != client.OpStart {
			return m.toast(n+" is a job: r runs it, there is nothing to "+string(kind), true)
		}
		if ok && svc.Disabled {
			if len(svc.Profiles) == 0 {
				return m.toast(n+" is not part of the project right now (disabled by a profile)", true)
			}
			return m.toast(n+" is off: its profile ("+strings.Join(svc.Profiles, ", ")+") is not enabled — docker compose --profile "+svc.Profiles[0]+" up", true)
		}
	}
	if kind == client.OpRestart || kind == client.OpBuild || kind == client.OpStart {
		// a job is not restarted, it is run again
		if jobs, rest := m.splitJobs(names); len(jobs) > 0 {
			mm, cmd := m.runJobs(jobs)
			if len(rest) > 0 {
				m2, cmd2 := mm.applyVerb(kind, rest)
				return m2, tea.Batch(cmd, cmd2)
			}
			return mm, cmd
		}
	}
	act := client.Action{Kind: kind, Services: names}
	if kind == client.OpRecreate || kind == client.OpRemove || kind == client.OpKill {
		return m.openConfirm(act)
	}
	return m.runAction(act)
}

// splitJobs separates the declared jobs from the services among names.
func (m Model) splitJobs(names []string) (jobs, rest []string) {
	for _, n := range names {
		if svc, ok := m.ck.snap.Service(n); ok && svc.Job {
			jobs = append(jobs, n)
		} else {
			rest = append(rest, n)
		}
	}
	return jobs, rest
}

func (m Model) openConfirm(act client.Action) (Model, tea.Cmd) {
	if why, ok := m.mutable(); !ok {
		return m.toast(why, true)
	}
	id := m.ov.cf.id + 1
	cf := confirm{id: id, act: act}
	c := m.ck
	target := opTarget(act)
	name := m.refNow().Name
	switch act.Kind {
	case client.OpUp:
		cf.title = fmt.Sprintf("Start the %s project?", name)
		cf.lines = []string{"Its services are created and started, in the background."}
	case client.OpStop:
		cf.title = fmt.Sprintf("Stop the %s project?", name)
		cf.lines = []string{"The containers are stopped, not removed."}
	case client.OpDown:
		cf.title = fmt.Sprintf("Stop and remove the %s project?", name)
		if c == nil { // on the project list, nothing has been read yet
			cf.lines = []string{"The containers and the networks are removed."}
		} else {
			cf.lines = []string{fmt.Sprintf("%d containers (%d services) and the networks are removed.", containerCount(c.snap), len(c.snap.Services))}
			if len(c.snap.Networks) > 0 {
				cf.lines = append(cf.lines, "networks: "+strings.Join(c.snap.Networks, ", "))
			}
			cf.vols = c.snap.Volumes
		}
		cf.canVols, cf.canOrph, cf.canImg = true, true, true
	case client.OpKill:
		cf.title = "Kill " + target + "?"
		cf.lines = []string{"The processes are stopped at once (SIGKILL), without a graceful shutdown."}
	case client.OpRecreate:
		cf.title = "Force-recreate " + target + "?"
		cf.lines = []string{"The containers are removed and created again, even if nothing changed."}
	case client.OpRemove:
		cf.title = "Remove the stopped containers of " + target + "?"
		cf.lines = []string{"Their writable layers are lost; named volumes are kept."}
	}
	m.ov = overlay{kind: ovConfirm, cf: cf}
	return m, tea.Tick(time.Second, func(time.Time) tea.Msg { return armMsg{id: id} })
}

func (m Model) keysConfirm(k tea.KeyPressMsg) (Model, tea.Cmd) {
	cf := m.ov.cf
	switch k.String() {
	case "esc", "n", "q":
		m.ov = overlay{}
		return m, nil
	case "v":
		if cf.canVols {
			cf.act.Volumes = !cf.act.Volumes
		}
	case "o":
		if cf.canOrph {
			cf.act.Orphans = !cf.act.Orphans
		}
	case "i":
		if cf.canImg {
			cf.act.Images = !cf.act.Images
		}
	case "f":
		if !cf.generic && cf.act.Kind == client.OpDown {
			act := cf.act
			return m.openFormWith("down", func(f *formState) {
				f.setBool("remove-orphans", act.Orphans)
				f.setBool("volumes", act.Volumes)
				if act.Images {
					if fl := f.field("rmi"); fl != nil {
						fl.choice = slices.Index(fl.choices, "all")
					}
				}
			})
		}
	case "y", "enter":
		if !cf.armed {
			return m, nil // typed ahead: ignored until armed
		}
		if cf.generic {
			return m.executeGeneric(cf.act, cf.handoff, cf.mutating)
		}
		m.ov = overlay{}
		return m.runAction(cf.act)
	}
	m.ov.cf = cf
	return m, nil
}

// ───────────────────────────── views ─────────────────────────────

func (m Model) viewOverlay(r rend) string {
	return r.hitLines(hitAct{kind: hitInside}, m.overlayBox(r))
}

func (m Model) overlayBox(r rend) string {
	switch m.ov.kind {
	case ovHelp:
		return m.viewHelp(r)
	case ovPicker:
		return m.viewPicker(r)
	case ovUp:
		return m.viewUp(r)
	case ovPalette:
		return m.viewPalette(r)
	case ovViewer:
		return m.viewViewer(r)
	case ovForm:
		return m.viewForm(r)

	case ovConfirm:
		return m.viewConfirm(r)
	case ovDiag:
		return m.viewDiag(r)
	case ovCard:
		return m.viewCardOverlay(r)
	case ovQuit:
		return m.viewQuit(r)
	}
	return ""
}

func (m Model) viewPicker(r rend) string {
	t := r.t
	p := r.with(t.panel)
	pk := m.ov.pk
	vis := pk.visible()
	width := min(m.width-8, 64)
	body := []string{""}
	cols := 2
	if len(vis) > 12 || width < 46 {
		cols = 1
	}
	colW := (width - 6) / cols
	var cells []string
	for i, it := range vis {
		sel := i == pk.cursor
		pr := p.rowRend(sel)
		num := "  "
		if it.num > 0 && pk.filter == "" {
			num = pr.txt(t.muted, itoa(it.num)) + pr.sp(1)
		}
		mark := pr.sp(2)
		if pk.marks[it.name] {
			mark = pr.bold(t.accent, t.ch("◉", "x")) + pr.sp(1)
		}
		cur := pr.sp(1)
		if sel {
			cur = pr.bold(t.accent, t.ch("▸", ">"))
		}
		cell := cur + mark + num + pr.txt(t.stateColor(it.st), t.glyph(it.st, m.spin)) + pr.sp(1) + pr.bold(t.fg, it.name)
		cells = append(cells, p.hit(hitAct{kind: hitCursor, n: i}, p.finishRow(pr.pad(cell, colW), colW, sel)))
	}
	rows := (len(cells) + cols - 1) / cols
	for i := 0; i < rows; i++ {
		parts := []string{p.sp(1)}
		for c := 0; c < cols; c++ {
			if j := c*rows + i; j < len(cells) {
				parts = append(parts, cells[j])
			}
		}
		body = append(body, strings.Join(parts, ""))
	}
	if len(vis) == 0 {
		body = append(body, p.sp(2)+p.txt(t.muted, "no service matches “"+pk.filter+"”"))
	}
	body = append(body, "")
	filter := p.txt(t.muted, "type to filter")
	if pk.filter != "" {
		filter = p.txt(t.fg, "filter: "+pk.filter) + p.txt(t.accent, t.ch("▏", "_"))
	}
	hints := "enter pick · 1-9 direct · space mark · * all · esc cancel"
	if pk.purpose == pickScope {
		hints = "enter apply · space mark · * all services · esc cancel"
	}
	body = append(body, p.sp(1)+filter, p.sp(1)+p.txt(t.muted, hints))
	if pk.purpose == pickVerb {
		act := client.Action{Kind: pk.verb}
		if pk.cursor < len(vis) {
			act.Services = []string{vis[pk.cursor].name}
		}
		body = append(body, p.sp(1)+p.txt(t.faint, "$ ")+p.txt(t.fg, act.CLI(m.ck.ref)))
	}
	return p.box(p.bold(t.fg, pk.title), p.txt(t.muted, pk.key), body, width, len(body)+2, t.accent)
}

func (m Model) viewConfirm(r rend) string {
	t := r.t
	p := r.with(t.panel)
	cf := m.ov.cf
	width := min(m.width-8, 70)
	danger := cf.act.Volumes || cf.act.Images || cf.danger
	bc := t.warn
	if danger {
		bc = t.err
	}
	check := func(on bool, k, label, detail string, dng bool) string {
		box := p.txt(t.muted, "[ ]")
		col := t.fg
		if on {
			box = p.bold(t.accent, "[x]")
			if dng {
				box, col = p.bold(t.err, "[x]"), t.err
			}
		}
		return p.hitKey(k, p.sp(1)+box+p.sp(1)+p.bold(t.accent, k)+p.sp(2)+p.txt(col, padRight(label, 18))+p.txt(t.muted, detail))
	}
	body := []string{"", p.sp(1) + p.bold(t.fg, cf.title)}
	for _, l := range cf.lines {
		body = append(body, p.sp(1)+p.txt(t.sub, l))
	}
	body = append(body, "")
	if cf.canOrph {
		body = append(body, check(cf.act.Orphans, "o", "remove orphans", "services removed from the file", false))
	}
	if cf.canVols {
		detail := "named and anonymous: data is lost"
		if len(cf.vols) > 0 {
			detail = strings.Join(cf.vols, ", ") + " (and anonymous ones)"
		}
		body = append(body, check(cf.act.Volumes, "v", "delete volumes", detail, true))
	}
	if cf.canImg {
		body = append(body, check(cf.act.Images, "i", "delete images", "images of the services", true))
		body = append(body, p.sp(1)+p.keycap("f")+p.txt(t.sub, " more flags: timeout, rmi local…"))
	}
	body = append(body, "", p.sp(1)+p.txt(t.muted, "equivalent command"), p.sp(1)+p.txt(t.faint, "$ ")+p.txt(t.fg, cf.act.CLI(m.refNow())), "")
	if danger {
		body = append(body, p.sp(1)+p.bold(t.err, t.ch("▲", "!")+" data will be permanently deleted"), "")
	}
	yes := " y  " + verbLabel(cf.act)
	if !cf.armed {
		yes += " (armed in 1s) "
	} else {
		yes += " "
	}
	var yesBtn, noBtn string
	if t.NoColor {
		yesBtn, noBtn = "[ "+strings.TrimSpace(yes)+" ]", "[ esc  Cancel ]"
	} else {
		yesStyle := lipgloss.NewStyle().Background(bc).Foreground(t.onAcc).Bold(true)
		if !cf.armed {
			yesStyle = yesStyle.Faint(true)
		}
		yesBtn = yesStyle.Render(yes)
		noBtn = lipgloss.NewStyle().Background(t.keyBg).Foreground(t.fg).Bold(true).Render(" esc  Cancel ")
	}
	btns := p.hitKey("esc", noBtn) + p.sp(3) + p.hitKey("y", yesBtn)
	body = append(body, p.sp(max((width-4-w(btns))/2, 1))+btns, "")
	return p.box(p.bold(t.fg, string(cf.act.Kind))+p.txt(t.muted, " · confirm"), p.txt(t.muted, "esc cancels"), body, width, len(body)+2, bc)
}

func verbLabel(a client.Action) string {
	switch {
	case a.Command != "":
		return "Run " + firstWord(a.Command)
	case a.Kind == client.OpDown && (a.Volumes || a.Images):
		return "Down and delete data"
	case a.Kind == client.OpDown:
		return "Down"
	case a.Kind == client.OpUp:
		return "Up"
	case a.Kind == client.OpStop:
		return "Stop"
	case a.Kind == client.OpKill:
		return "Kill"
	case a.Kind == client.OpRemove:
		return "Remove"
	}
	return "Recreate"
}

func (m Model) viewQuit(r rend) string {
	t := r.t
	p := r.with(t.panel)
	body := []string{
		"",
		p.sp(1) + p.bold(t.fg, fmt.Sprintf("%d operation(s) still running", m.runningOps())),
		p.sp(1) + p.txt(t.sub, "Quitting stops following them; containers already changed stay changed."),
		"",
		p.sp(1) + p.keycap("y") + p.txt(t.sub, " quit anyway   ") + p.keycap("esc") + p.txt(t.sub, " stay"),
		"",
	}
	return p.box(p.bold(t.fg, "quit?"), "", body, min(m.width-8, 64), len(body)+2, t.warn)
}

// openGenericConfirm asks before a command of the form or the palette runs.
func (m Model) openGenericConfirm(act client.Action, f formState, danger []string) (Model, tea.Cmd) {
	id := m.ov.cf.id + 1
	cf := confirm{id: id, act: act, generic: true, handoff: f.foreground(), mutating: f.mutating(), danger: len(danger) > 0}
	cf.title = "Run " + f.path + "?"
	cf.lines = []string{f.info.Short}
	if len(danger) > 0 {
		cf.lines = append(cf.lines, "Dangerous flags: "+strings.Join(danger, " ")+" (data is deleted or leaves this machine).")
	}
	m.ov = overlay{kind: ovConfirm, cf: cf}
	return m, tea.Tick(time.Second, func(time.Time) tea.Msg { return armMsg{id: id} })
}
