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
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// input is a one-line text field: enough for filters, search and paths.
type input struct {
	val string
	on  bool
}

func (in input) handle(k tea.KeyPressMsg) input {
	switch k.String() {
	case "backspace":
		if r := []rune(in.val); len(r) > 0 {
			in.val = string(r[:len(r)-1])
		}
	case "ctrl+u":
		in.val = ""
	case "space":
		in.val += " "
	default:
		if k.Text != "" && !strings.ContainsAny(k.Text, "\x1b\r\n") {
			in.val += k.Text
		}
	}
	return in
}

type projRow struct {
	sum    client.ProjectSummary
	here   bool
	absent bool // here, but nothing was ever created on the engine
}

type projectsState struct {
	loading  bool
	inflight bool      // a refresh is on its way
	nextAt   time.Time // when the next refresh is due
	fetched  bool
	resolved bool
	placed   bool
	err      string
	list     []client.ProjectSummary
	here     *client.Ref
	rows     []projRow
	cursor   int
	filter   input
}

// rebuild recomputes the rows; with place it puts the cursor on the project of
// the working directory once both facts (list, here) are known.
func (p projectsState) rebuild(place bool) projectsState {
	p.rows = nil
	hereSeen := false
	for _, s := range p.list {
		row := projRow{sum: s}
		if p.here != nil && p.here.Name == s.Ref.Name {
			row.here, hereSeen = true, true
			if len(s.Ref.ConfigFiles) == 0 {
				row.sum.Ref = *p.here
			}
			row.sum.Ref.Problem = p.here.Problem
		}
		p.rows = append(p.rows, row)
	}
	if p.here != nil && !hereSeen {
		p.rows = append(p.rows, projRow{sum: client.ProjectSummary{Ref: *p.here, Status: "not created"}, here: true, absent: true})
	}
	sort.SliceStable(p.rows, func(i, j int) bool {
		a, b := p.rows[i], p.rows[j]
		if a.here != b.here {
			return a.here
		}
		if (a.sum.Running > 0) != (b.sum.Running > 0) {
			return a.sum.Running > 0
		}
		return a.sum.Ref.Name < b.sum.Ref.Name
	})
	if place && p.resolved && (p.fetched || p.err != "") {
		p.cursor, p.placed = 0, true
	}
	vis := p.visible()
	if p.cursor >= len(vis) {
		p.cursor = max(len(vis)-1, 0)
	}
	return p
}

// keep puts the cursor back on the row of a project, wherever the rebuild
// moved it.
func (p projectsState) keep(name string) projectsState {
	if i := slices.IndexFunc(p.visible(), func(r projRow) bool { return r.sum.Ref.Name == name }); i >= 0 {
		p.cursor = i
	}
	return p
}

// projectsEvery is the pace of the refresh of the list: every 2 s, up to every
// 5 s when the engine is slow to answer.
func projectsEvery(took time.Duration) time.Duration {
	return min(max(10*took, 2*time.Second), 5*time.Second)
}

// maybeRefreshProjects reads the list again when it is due, so that a stack
// started elsewhere shows up without a key press. It waits while an overlay is
// open: the rows stay where the overlay's target was picked.
func (m Model) maybeRefreshProjects() (Model, tea.Cmd) {
	if m.proj.inflight || m.ov.kind != ovNone || m.now.Before(m.proj.nextAt) {
		return m, nil
	}
	m.proj.inflight = true
	return m, projectsCmd(m.opts.Context, m.opts.Client)
}

func (p projectsState) visible() []projRow {
	if p.filter.val == "" {
		return p.rows
	}
	q := strings.ToLower(p.filter.val)
	var out []projRow
	for _, r := range p.rows {
		if strings.Contains(strings.ToLower(r.sum.Ref.Name), q) || strings.Contains(strings.ToLower(r.sum.Ref.WorkingDir), q) {
			out = append(out, r)
		}
	}
	return out
}

func (p projectsState) selected() (projRow, bool) {
	vis := p.visible()
	if p.cursor < 0 || p.cursor >= len(vis) {
		return projRow{}, false
	}
	return vis[p.cursor], true
}

// keysProjects handles a key on the project list.
func (m Model) keysProjects(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.proj.filter.on {
		switch k.String() {
		case "esc":
			m.proj.filter = input{}
		case "enter":
			m.proj.filter.on = false
		default:
			m.proj.filter = m.proj.filter.handle(k)
		}
		m.proj = m.proj.rebuild(false)
		return m, nil
	}
	vis := m.proj.visible()
	switch k.String() {
	case "up", "k":
		m.proj.cursor = max(m.proj.cursor-1, 0)
	case "down", "j":
		m.proj.cursor = min(m.proj.cursor+1, max(len(vis)-1, 0))
	case "home", "g":
		m.proj.cursor = 0
	case "end", "G":
		m.proj.cursor = max(len(vis)-1, 0)
	case "enter":
		if row, ok := m.proj.selected(); ok {
			return m.openRow(row)
		}
		return m.toast("no project selected — press o to browse for a compose file", false)
	case "o":
		return m.enterBrowser()
	case "U", "S", "D":
		return m.projectAction(k.String())
	case "/":
		m.proj.filter.on = true
	case "esc":
		if m.proj.filter.val != "" {
			m.proj.filter = input{}
			m.proj = m.proj.rebuild(false)
		}
	case "r":
		m.proj.loading, m.proj.inflight = true, true
		return m, tea.Batch(projectsCmd(m.opts.Context, m.opts.Client), pingCmd(m.opts.Context, m.opts.Client))
	}
	return m, nil
}

// projectAction asks before up, stop or down runs on the selected project; the
// command then runs in the viewer, so the list is never left.
func (m Model) projectAction(key string) (Model, tea.Cmd) {
	row, ok := m.proj.selected()
	if !ok {
		return m.toast("no project selected", false)
	}
	var act client.Action
	switch key {
	case "U":
		if !row.sum.Ref.HasModel() {
			return m.toast("up needs its compose file: open the project with enter, or browse for it with o", true)
		}
		act = client.Action{Kind: client.OpUp}
	case "S":
		act = client.Action{Kind: client.OpStop}
	case "D":
		act = client.Action{Kind: client.OpDown, Orphans: true}
	}
	return m.openConfirm(act)
}

// openRow opens a project: by its compose file when known (so that up and
// watch work), by its name otherwise (label-only mode).
func (m Model) openRow(row projRow) (tea.Model, tea.Cmd) {
	return m.openProject(row.sum.Ref)
}

// ───────────────────────────── view ─────────────────────────────

func shortPath(p, home string) string {
	if home != "" && (p == home || strings.HasPrefix(p, home+string(filepath.Separator))) {
		return "~" + p[len(home):]
	}
	return p
}

func baseNames(files []string) string {
	var out []string
	for _, f := range files {
		out = append(out, filepath.Base(f))
	}
	return strings.Join(out, " + ")
}

// header is the top line shared by every screen.
func (m Model) header(r rend, where string, width int) string {
	t := r.t
	logo := lipgloss.NewStyle().Background(t.accent).Foreground(t.onAcc).Bold(true).Render(" " + t.ch("◆", "*") + " compose ")
	if t.NoColor {
		logo = r.bold(t.fg, "[compose]")
	}
	left := logo + r.sp(1) + r.bold(t.fg, where) + m.settingsPills(r)
	sep := r.txt(t.faint, "  "+t.ch("│", "|")+"  ")
	ctx := m.env.Context
	if ctx == "" {
		ctx = m.env.Host
	}
	wide := width >= 100
	eng := r.bold(t.err, t.ch("✗", "x")+" engine unreachable")
	if m.engineOK {
		eng = r.txt(t.ok, t.ch("●", "*")) + r.txt(t.sub, " engine")
		if m.env.ServerVersion != "" && wide {
			eng += r.txt(t.sub, " "+m.env.ServerVersion)
		}
	}
	clock := r.txt(t.faint, "  ") + r.txt(t.sub, m.now.Format("15:04:05")+" ")
	context := ""
	if wide && ctx != "" {
		context = r.txt(t.muted, "context ") + r.txt(t.sub, ctx) + sep
	}
	// the version goes first when the line is full: never the logo, the engine or the clock
	right := context + m.composeTag(r, wide) + eng + clock
	if w(left)+w(right)+2 > width {
		right = context + eng + clock
	}
	if w(left)+w(right)+2 > width {
		right = eng + clock
	}
	return r.lr(left, right, width)
}

func (m Model) statusParts(r rend) string {
	if m.note.text == "" {
		return ""
	}
	col := r.t.sub
	if m.note.bad {
		col = r.t.err
	}
	return r.bold(col, m.note.text)
}

func (m Model) viewProjects(r rend) string {
	t := r.t
	width, height := m.width, m.height
	lines := []string{m.header(r, "projects", width), r.sp(width)}
	vis := m.proj.visible()
	wide := width >= 120
	listW := width
	prevW := 0
	if wide {
		prevW = min(64, width*2/5)
		listW = width - prevW - 1
	}
	hint := r.txt(t.muted, fmt.Sprintf("%d on this engine", len(m.proj.rows)))
	if m.proj.filter.on || m.proj.filter.val != "" {
		hint = r.txt(t.fg, "/"+m.proj.filter.val) + r.txt(t.accent, m.cursorMark(m.proj.filter.on)) + r.txt(t.muted, fmt.Sprintf("  %d match", len(vis)))
	}
	bodyH := height - len(lines) - 3 // footer, status, spacing
	listH := min(bodyH, max(len(vis)+4, 7))
	if m.proj.loading || m.proj.err != "" || len(m.proj.rows) == 0 {
		listH = min(bodyH, 12)
	}
	list := r.box(r.bold(t.fg, "Compose projects"), hint, m.projectRows(r, vis, listW-4, listH-2), listW, listH, t.accent)
	var left []string
	left = append(left, list)
	if rest := bodyH - listH; rest >= 6 {
		browse := m.browseCard(r, listW)
		left = append(left, browse)
		if rest2 := rest - lipgloss.Height(browse); rest2 >= 7 {
			left = append(left, m.keysCard(r, listW))
		}
	}
	leftCol := lipgloss.JoinVertical(lipgloss.Left, left...)
	body := leftCol
	if wide {
		body = lipgloss.JoinHorizontal(lipgloss.Top, leftCol, " ", m.projectPreview(r, prevW, bodyH))
	}
	lines = append(lines, body)
	out := strings.Join(lines, "\n")
	// pin footer and status to the last two rows
	gap := height - lipgloss.Height(out) - 2
	if gap > 0 {
		out += strings.Repeat("\n", gap)
	}
	return out + "\n" + r.footer(m.projectHints(), width) + "\n" + m.statusLine(r, width)
}

func (m Model) cursorMark(on bool) string {
	if on {
		return m.th.ch("▏", "_")
	}
	return ""
}

func (m Model) projectHints() []keyHint {
	return []keyHint{
		{"enter", "open", 0, 0},
		{"o", "browse folders", 1, 0},
		{"/", "filter", 3, 0},
		{"U", "up", 5, 1},
		{"S", "stop", 5, 1},
		{"D", "down", 5, 1},
		{"r", "refresh", 4, 2},
		{"↑↓", "move", 2, 2},
		{"?", "help", 0, 3},
		{"q", "quit", 0, 3},
	}
}

func (m Model) statusLine(r rend, width int) string {
	t := r.t
	left := ""
	if s := m.statusParts(r); s != "" {
		left = r.sp(1) + s
	} else if m.screen == scrProjects {
		left = r.sp(1) + r.txt(t.muted, "Compose cockpit · opens on the projects of this engine · ") + r.txt(t.sub, "docker compose tui")
	}
	return r.pad(left, width)
}

func (m Model) projectRows(r rend, vis []projRow, width, height int) []string {
	t := r.t
	if m.proj.loading && len(m.proj.rows) == 0 {
		return []string{"", r.sp(2) + r.txt(t.sub, "Loading projects… "+t.glyph(client.StateBuilding, m.spin))}
	}
	if m.proj.err != "" && len(m.proj.rows) == 0 {
		return []string{
			"", r.sp(2) + r.bold(t.err, t.ch("✗", "x")+" Cannot reach the Docker engine"),
			r.sp(2) + r.txt(t.sub, firstLine(m.proj.err)),
			"", r.sp(2) + r.txt(t.sub, "Check that Docker is running, or pick another context:"),
			r.sp(2) + r.txt(t.muted, "$ ") + r.txt(t.fg, "docker context ls"),
			"", r.sp(2) + r.keycap("r") + r.txt(t.sub, " retry   ") + r.keycap("o") + r.txt(t.sub, " browse for a compose file anyway"),
		}
	}
	if len(m.proj.rows) == 0 {
		return []string{
			"", r.sp(2) + r.bold(t.fg, "No Compose project yet"),
			r.sp(2) + r.txt(t.sub, "Nothing is running or stopped on this engine, and the current directory has no compose file."),
			"", r.sp(2) + r.keycap("o") + r.txt(t.sub, " browse folders and open a compose file"),
		}
	}
	if len(vis) == 0 {
		return []string{"", r.sp(2) + r.txt(t.sub, "No project matches the filter. ") + r.keycap("esc") + r.txt(t.sub, " clears it")}
	}
	nameW := 10
	for _, row := range vis {
		nameW = max(nameW, w(row.sum.Ref.Name))
	}
	nameW = min(nameW, 24)
	head := r.sp(4) + r.txt(t.muted, padRight("PROJECT", nameW+2)+padRight("STATE", 16)+"LOCATION")
	rows := []string{head}
	top := 0
	if m.proj.cursor >= height-2 {
		top = m.proj.cursor - (height - 2) + 1
	}
	for i := top; i < len(vis) && len(rows) < height; i++ {
		rows = append(rows, r.hit(hitAct{kind: hitCursor, n: i}, m.projectRow(r, vis[i], i == m.proj.cursor, nameW, width)))
	}
	return rows
}

func stateCell(r rend, row projRow) string {
	t := r.t
	s := row.sum
	switch {
	case s.Ref.Problem != "" && (row.absent || s.Running+s.Stopped == 0):
		return r.bold(t.warn, t.ch("⚠", "!")+" invalid file")
	case s.Ref.Problem != "":
		return r.bold(t.warn, t.ch("⚠", "!")+" invalid file") + r.txt(t.muted, fmt.Sprintf(" %d up", s.Running))
	case row.absent:
		return r.txt(t.muted, t.glyph(client.StateNotCreated, 0)+" not created")
	case s.Running > 0 && s.Stopped > 0:
		return r.txt(t.ok, t.glyph(client.StateRunning, 0)+fmt.Sprintf(" %d up", s.Running)) + r.txt(t.muted, fmt.Sprintf(" %d off", s.Stopped))
	case s.Running > 0:
		return r.txt(t.ok, t.glyph(client.StateRunning, 0)+fmt.Sprintf(" %d running", s.Running))
	case s.Stopped > 0:
		return r.txt(t.muted, t.glyph(client.StateExited, 0)+fmt.Sprintf(" %d stopped", s.Stopped))
	}
	return r.txt(t.muted, s.Status)
}

func (m Model) projectRow(r rend, row projRow, sel bool, nameW, width int) string {
	t := r.t
	rr := r.rowRend(sel)
	cur := rr.sp(2)
	if sel {
		cur = rr.bold(t.accent, t.ch("▸", ">")) + rr.sp(1)
	}
	name := rr.pad(rr.bold(t.fg, row.sum.Ref.Name), nameW)
	dir := shortPath(row.sum.Ref.WorkingDir, m.opts.Home)
	loc := rr.txt(t.sub, dir)
	if dir == "" {
		loc = rr.txt(t.muted, "(containers only: no compose file known)")
	}
	line := rr.sp(1) + cur + name + rr.sp(2) + padRightRend(rr, stateCell(rr, row), 16) + loc
	if row.here {
		line = rr.pad(line, width-7) + rr.txt(t.accent, t.ch("◆", "*")+" here ")
	}
	return r.finishRow(line, width, sel)
}

func padRightRend(r rend, s string, width int) string {
	if n := w(s); n < width {
		return s + r.sp(width-n)
	}
	return s
}

func (m Model) projectPreview(r rend, width, height int) string {
	t := r.t
	row, ok := m.proj.selected()
	var body []string
	title := r.bold(t.fg, "selection")
	if !ok {
		body = []string{"", r.txt(t.muted, " Select a project to see where it lives.")}
		return r.box(title, "", body, width, height, t.border)
	}
	s := row.sum
	title = r.bold(t.fg, s.Ref.Name)
	body = append(body, "", r.txt(t.muted, " state     ")+stateCell(r, row))
	if row.here {
		body = append(body, r.txt(t.muted, " origin    ")+r.txt(t.accent, "the current directory"))
	}
	body = append(body, r.txt(t.muted, " folder    ")+r.txt(t.sub, shortPath(s.Ref.WorkingDir, m.opts.Home)))
	if s.Ref.Problem != "" {
		body = append(body, "", r.bold(t.warn, " the compose file cannot be loaded:"))
		for _, l := range wrapText(firstLine(s.Ref.Problem), width-6) {
			body = append(body, r.sp(2)+r.txt(t.err, l))
		}
		body = append(body, r.txt(t.muted, " enter opens the project by name (logs, stop, restart, down)"), r.txt(t.muted, " until it is fixed; the file is re-read every few seconds"))
	}
	for i, f := range s.Ref.ConfigFiles {
		lbl := "           "
		if i == 0 {
			lbl = " files     "
		}
		body = append(body, r.txt(t.muted, lbl)+r.txt(t.sub, shortPath(f, m.opts.Home)))
	}
	if len(s.Ref.ConfigFiles) == 0 {
		body = append(body, r.txt(t.muted, " files     ")+r.txt(t.sub, "unknown — label-only mode (no U up, no watch)"))
	}
	body = append(body, "", r.section("Services", "", width-4))
	body = append(body, m.previewServices(r, s.Ref.Name, width-4, max(height-len(body)-7, 3))...)
	body = append(body, "", r.txt(t.muted, " opens the cockpit: service strip, merged logs, activity"))
	if row.absent {
		body = append(body, r.txt(t.muted, " nothing is running yet — press ")+r.bold(t.accent, "U")+r.txt(t.muted, " inside to start it"))
	}
	body = append(body, "", r.sp(1)+r.keycap("enter")+r.txt(t.sub, " open  ")+r.keycap("o")+r.txt(t.sub, " browse"))
	return r.box(title, r.txt(t.muted, "selection"), body, width, min(height, len(body)+2), t.border)
}

func (m Model) browseCard(r rend, width int) string {
	t := r.t
	body := []string{
		"",
		r.sp(1) + r.txt(t.sub, "A Compose project can live anywhere on this machine."),
		r.sp(1) + r.keycap("o") + r.txt(t.sub, " browse folders: up to the drive root, ") + r.keycap("~") + r.txt(t.sub, " home, ") + r.keycap("g") + r.txt(t.sub, " type a path"),
		r.sp(1) + r.txt(t.muted, "Start the TUI from a folder with a compose file and it is preselected above."),
	}
	return r.box(r.bold(t.fg, "Open a compose file"), "", body, width, len(body)+2, t.border)
}

func (m Model) keysCard(r rend, width int) string {
	t := r.t
	row := func(a, b string) string { return r.sp(1) + r.keycap(a) + r.txt(t.sub, " "+padRight(b, 16)) }
	body := []string{
		"",
		row("enter", "open the cockpit") + row("o", "browse folders") + row("/", "filter"),
		row("↑↓", "move") + row("r", "refresh") + row("?", "all keys"),
		row("U", "up") + row("S", "stop") + row("D", "down"),
		"",
		r.sp(1) + r.txt(t.muted, "Inside a project: ") + r.bold(t.accent, "W") + r.txt(t.sub, " watch  ") +
			r.bold(t.accent, "r") + r.txt(t.sub, " restart  ") + r.bold(t.accent, "!") + r.txt(t.sub, " why"),
	}
	return r.box(r.bold(t.fg, "Keys"), r.txt(t.muted, "? opens the full list"), body, width, len(body)+2, t.border)
}

// composeTag is the version of this Compose, as the header shows it.
func (m Model) composeTag(r rend, withSep bool) string {
	v := m.env.ComposeVersion
	if v == "" {
		return ""
	}
	tag := r.txt(r.t.muted, "compose ") + r.txt(r.t.sub, v)
	if withSep {
		return tag + r.txt(r.t.faint, "  "+r.t.ch("│", "|")+"  ")
	}
	return tag + r.sp(2)
}
