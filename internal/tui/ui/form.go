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
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The generic flag form: one command of the CLI, one field per visible flag,
// built from the inventory of the cobra tree and the dispositions
// (client/commands.go), and the exact classic command shown live below.

type fieldKind int

const (
	fkBool fieldKind = iota
	fkChoice
	fkText
	fkInt
	fkList
	fkServices
)

type formField struct {
	kind     fieldKind
	name     string
	positive bool // a flag (else a positional argument)
	usage    string
	choices  []string
	text     string
	on       bool
	choice   int // index in choices, -1 = unset
	marks    map[string]bool
	sub      int // cursor among the services
	single   bool
	required bool
	danger   bool
	mutates  bool
	def      string
}

type formState struct {
	opened   string // what the form showed when it opened: a click outside closes it only while it is unchanged
	settings bool   // the global flags: enter applies them instead of running a command
	path     string
	info     client.CommandInfo
	disp     client.CommandDisp
	ref      client.Ref
	fields   []formField
	cursor   int
	top      int
	err      string
	services []string
}

// viewSnap is the snapshot of the cockpit, else of the selected project's preview.
func (m Model) viewSnap() *client.Snapshot {
	if m.screen == scrCockpit && m.ck != nil {
		return &m.ck.snap
	}
	if row, ok := m.proj.selected(); ok {
		if p, ok := m.previews[row.sum.Ref.Name]; ok {
			return &p.snap
		}
	}
	return nil
}

// serviceNames are the services the open project (or the selected one) has.
func (m Model) serviceNames() []string {
	snap := m.viewSnap()
	if snap == nil {
		return nil
	}
	var out []string
	for _, s := range snap.Services {
		out = append(out, s.Name)
	}
	return out
}

func newForm(path string, ref client.Ref, services []string, focus string) (formState, bool) {
	info, ok := client.Command(path)
	if !ok {
		return formState{}, false
	}
	disp := client.Dispositions[path]
	f := formState{path: path, info: info, disp: disp, ref: ref, services: services}
	for _, p := range disp.Pos {
		fl := formField{name: p.Name, required: p.Required, usage: p.Name, text: p.Default, def: p.Default}
		switch {
		case p.Kind == client.PosService && len(services) > 0:
			fl.kind, fl.marks, fl.single = fkServices, map[string]bool{}, !p.Variadic
			if focus != "" && slices.Contains(services, focus) && (p.Required || len(disp.Pos) > 1 || disp.Focus) {
				fl.marks[focus] = true
			}
		case p.Variadic && p.Kind == client.PosService:
			fl.kind = fkList
		default:
			fl.kind = fkText
		}
		f.fields = append(f.fields, fl)
	}
	set := map[string]bool{}
	for _, d := range disp.Defaults {
		set[d.Name] = true
	}
	for _, fi := range info.Flags {
		if st, _, _ := client.FlagStatus(path, fi); st != client.StatusCovered && st != client.StatusPartial {
			continue
		}
		fd := disp.Flags[fi.Name]
		fl := formField{name: fi.Name, positive: true, usage: fi.Usage, choice: -1, danger: fd.Danger, mutates: fd.Mutates, def: fi.Default, required: fd.Required}
		switch {
		case fi.Type == "bool":
			fl.kind, fl.on = fkBool, set[fi.Name] || fi.Default == "true"
		case len(fi.Choices()) > 0:
			fl.kind, fl.choices = fkChoice, fi.Choices()
		case fi.Type == "int":
			fl.kind = fkInt
		case fi.Type == "stringArray" || fi.Type == "list" || fi.Type == "filter":
			fl.kind = fkList
		default:
			fl.kind = fkText
		}
		f.fields = append(f.fields, fl)
	}
	return f, true
}

func (f formState) field(name string) *formField {
	for i := range f.fields {
		if f.fields[i].positive && f.fields[i].name == name {
			return &f.fields[i]
		}
	}
	return nil
}

func (f formField) isSet() bool {
	switch f.kind {
	case fkBool:
		return f.on
	case fkChoice:
		return f.choice >= 0
	case fkServices:
		return len(f.marks) > 0
	}
	return strings.TrimSpace(f.text) != ""
}

// foreground tells that the command must own the terminal.
func (f formState) foreground() bool {
	if f.disp.Exec == client.ExecHandoff {
		for _, n := range f.disp.ViewerIf {
			if fl := f.field(n); fl != nil && fl.isSet() {
				return false
			}
		}
		return true
	}
	if n := f.disp.Unticked; n != "" {
		if fl := f.field(n); fl != nil && !fl.on {
			return true
		}
	}
	for _, n := range f.disp.Foreground {
		if fl := f.field(n); fl != nil && fl.isSet() {
			return true
		}
	}
	return false
}

// dangerSet lists the red flags that are set.
func (f formState) dangerSet() []string {
	var out []string
	for _, fl := range f.fields {
		if fl.positive && fl.danger && fl.isSet() {
			out = append(out, "--"+fl.name)
		}
	}
	return out
}

// mutating: the command changes something, now or because of a flag.
func (f formState) mutating() bool {
	if f.disp.Mutating {
		return true
	}
	for _, fl := range f.fields {
		if fl.positive && fl.mutates && fl.isSet() {
			return true
		}
	}
	return false
}

func (f formState) action() client.Action {
	a := client.Action{Command: f.path, Kind: client.OpKind(firstWord(f.path))}
	foreground := f.foreground() && f.disp.Exec != client.ExecHandoff
	for _, fl := range f.fields {
		switch {
		case !fl.positive:
			f.addPositional(&a, fl)
		case foreground && fl.name == f.disp.Unticked:
			// a foreground up is not detached
		default:
			if fv, ok := fl.flagValue(); ok {
				a.Flags = append(a.Flags, fv)
			}
		}
	}
	if f.disp.AutoYes && !slices.ContainsFunc(a.Flags, func(v client.FlagValue) bool { return v.Name == "yes" }) {
		a.Flags = append(a.Flags, client.FlagValue{Name: "yes"})
	}
	return a
}

// addPositional puts the value of a positional field in the services or the arguments.
func (f formState) addPositional(a *client.Action, fl formField) {
	var words []string
	switch fl.kind {
	case fkServices:
		for _, s := range f.services {
			if fl.marks[s] {
				words = append(words, s)
			}
		}
		a.Services = append(a.Services, words...)
		return
	case fkList:
		words = shellSplit(fl.text)
	default:
		if v := strings.TrimSpace(fl.text); v != "" {
			words = shellSplit(v)
		}
	}
	if fl.name == "SERVICE" {
		a.Services = append(a.Services, words...)
	} else {
		a.Args = append(a.Args, words...)
	}
}

// flagValue is the flag a field stands for, when it is set.
func (fl formField) flagValue() (client.FlagValue, bool) {
	switch fl.kind {
	case fkBool:
		switch def := fl.def == "true"; {
		case fl.on && !def:
			return client.FlagValue{Name: fl.name}, true
		case !fl.on && def:
			return client.FlagValue{Name: fl.name, Values: []string{"false"}}, true // switched off: --pause=false
		}
		return client.FlagValue{}, false
	case fkChoice:
		if fl.choice >= 0 {
			return client.FlagValue{Name: fl.name, Values: []string{fl.choices[fl.choice]}}, true
		}
	case fkList:
		if vs := shellSplit(fl.text); len(vs) > 0 {
			return client.FlagValue{Name: fl.name, Values: vs}, true
		}
	default:
		if v := strings.TrimSpace(fl.text); v != "" {
			return client.FlagValue{Name: fl.name, Values: []string{v}}, true
		}
	}
	return client.FlagValue{}, false
}

var formConflicts = map[string][][2]string{
	"up":     {{"build", "no-build"}, {"force-recreate", "no-recreate"}, {"always-recreate-deps", "no-recreate"}},
	"create": {{"build", "no-build"}, {"force-recreate", "no-recreate"}},
	"run":    {{"detach", "rm"}},
}

// validate returns what is wrong with the form, or "".
func (f formState) validate() string {
	for _, fl := range f.fields {
		if fl.required && !fl.isSet() {
			if fl.positive {
				return "--" + fl.name + " is required"
			}
			return fl.name + " is required"
		}
		if fl.kind == fkInt && strings.TrimSpace(fl.text) != "" {
			if _, err := strconv.Atoi(strings.TrimSpace(fl.text)); err != nil {
				return "--" + fl.name + " needs a whole number"
			}
		}
	}
	for _, c := range formConflicts[f.path] {
		a, b := f.field(c[0]), f.field(c[1])
		if a != nil && b != nil && a.isSet() && b.isSet() {
			return "--" + c[0] + " and --" + c[1] + " cannot be combined"
		}
	}
	return ""
}

// shellSplit splits on spaces, honouring single and double quotes.
func shellSplit(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	has := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, has = r, true
		case r == ' ' || r == '\t':
			if has || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
		}
	}
	if has || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// ───────────────────────────── opening and running ─────────────────────────────

// openCommand opens the form of a command, or runs a read-only command that
// needs no input at once (asForm forces the form).
func (m Model) openCommand(path string, asForm bool) (Model, tea.Cmd) {
	disp, ok := client.ByPath(path)
	if !ok || disp.Exec == client.ExecGroup || disp.Exec == client.ExecNA || disp.Exec == client.ExecSettings {
		return m.toast("no such command in the TUI: "+path, true)
	}
	ref := m.refNow()
	focus := ""
	if m.screen == scrCockpit && m.ck != nil && m.ck.have && m.ck.focus < len(m.ck.snap.Services) {
		focus = m.ck.snap.Services[m.ck.focus].Name
	}
	f, ok := newForm(path, ref, m.serviceNames(), focus)
	if !ok {
		return m.toast("no such command in the TUI: "+path, true)
	}
	if disp.Mutating {
		if why, ok := m.mutable(); !ok {
			return m.toast(why, true)
		}
	}
	if !asForm && disp.Exec == client.ExecViewer {
		// run at once, for the whole project: the form is one tab away
		if all, _ := newForm(path, ref, m.serviceNames(), ""); all.validate() == "" {
			return m.openViewer(all.action(), false)
		}
	}
	f.opened = f.fingerprint()
	m.ov = overlay{kind: ovForm, fm: f}
	return m, nil
}

// openFormWith opens a command's form after pre has filled it in (the
// "more flags…" of the confirmation and of the up…/build… dialog).
func (m Model) openFormWith(path string, pre func(*formState)) (Model, tea.Cmd) {
	form, ok := newForm(path, m.refNow(), m.serviceNames(), "")
	if !ok {
		return m.toast("no such command in the TUI: "+path, true)
	}
	if form.disp.Mutating {
		if why, ok := m.mutable(); !ok {
			return m.toast(why, true)
		}
	}
	pre(&form)
	form.opened = form.fingerprint()
	m.ov = overlay{kind: ovForm, fm: form}
	return m, nil
}

func (f *formState) fieldAt(name string) *formField {
	for i := range f.fields {
		if !f.fields[i].positive && f.fields[i].name == name {
			return &f.fields[i]
		}
	}
	return nil
}

func (f *formState) setBool(name string, on bool) {
	if fl := f.field(name); fl != nil {
		fl.on = on
	}
}

func (m Model) submitForm() (Model, tea.Cmd) {
	f := m.ov.fm
	if msg := f.validate(); msg != "" {
		f.err = msg
		m.ov.fm = f
		return m, nil
	}
	if f.settings {
		return m.applySettings(f.settingsOf())
	}
	act := f.action()
	if f.mutating() {
		if why, ok := m.mutable(); !ok {
			f.err = why
			m.ov.fm = f
			return m, nil
		}
	}
	danger := f.dangerSet()
	if f.disp.Confirm || len(danger) > 0 {
		return m.openGenericConfirm(act, f, danger)
	}
	return m.executeGeneric(act, f.foreground(), f.mutating())
}

func (m Model) executeGeneric(act client.Action, handoff, mutating bool) (Model, tea.Cmd) {
	m.ov = overlay{}
	if handoff {
		return m.handoff(act)
	}
	return m.openViewer(act, mutating)
}

// ───────────────────────────── keys ─────────────────────────────

func (m Model) keysForm(k tea.KeyPressMsg) (Model, tea.Cmd) {
	f := m.ov.fm
	n := len(f.fields)
	if n == 0 {
		switch k.String() {
		case "esc":
			m.ov = overlay{}
		case "enter":
			return m.submitForm()
		}
		return m, nil
	}
	fl := &f.fields[f.cursor]
	f.err = ""
	s := k.String()
	switch s {
	case "esc":
		m.ov = overlay{}
		return m, nil
	case "enter":
		return m.submitForm()
	case "up", "shift+tab", "ctrl+p":
		f.cursor = max(f.cursor-1, 0)
	case "down", "tab", "ctrl+n":
		f.cursor = min(f.cursor+1, n-1)
	case "pgup":
		f.cursor = max(f.cursor-8, 0)
	case "pgdown":
		f.cursor = min(f.cursor+8, n-1)
	case "left", "right":
		d := 1
		if s == "left" {
			d = -1
		}
		switch fl.kind {
		case fkChoice:
			fl.choice = cycle(fl.choice, len(fl.choices), d)
		case fkServices:
			fl.sub = min(max(fl.sub+d, 0), max(len(f.services)-1, 0))
		case fkBool:
			fl.on = !fl.on
		}
	case "space":
		switch fl.kind {
		case fkBool:
			fl.on = !fl.on
		case fkChoice:
			fl.choice = cycle(fl.choice, len(fl.choices), 1)
		case fkServices:
			toggleService(fl, f.services)
		default:
			*fl = typeInto(*fl, k)
		}
	case "backspace", "ctrl+u":
		switch fl.kind {
		case fkChoice:
			fl.choice = -1
		case fkServices:
			fl.marks = map[string]bool{}
		case fkBool:
		default:
			*fl = typeInto(*fl, k)
		}
	default:
		if fl.kind == fkText || fl.kind == fkInt || fl.kind == fkList {
			*fl = typeInto(*fl, k)
		}
	}
	_, _, rows, _ := m.formLayout(f)
	m.ov.fm = f.scrolled(rows)
	return m, nil
}

func cycle(cur, n, d int) int {
	if n == 0 {
		return -1
	}
	next := cur + d
	if next >= n {
		return -1
	}
	if next < -1 {
		return n - 1
	}
	return next
}

func toggleService(fl *formField, services []string) {
	if fl.sub >= len(services) {
		return
	}
	name := services[fl.sub]
	marks := cloneSet(fl.marks)
	switch {
	case marks[name]:
		delete(marks, name)
	case fl.single:
		marks = map[string]bool{name: true}
	default:
		marks[name] = true
	}
	fl.marks = marks
}

func typeInto(fl formField, k tea.KeyPressMsg) formField {
	in := input{val: fl.text}.handle(k)
	fl.text = in.val
	return fl
}

// ───────────────────────────── view ─────────────────────────────

func (f formState) label(fl formField) string {
	switch {
	case !fl.positive:
		return fl.name
	default:
		return "--" + fl.name
	}
}

func (f formState) valueCell(r rend, m Model, idx int, fl formField, sel bool, room int) string {
	t := r.t
	cur := ""
	if sel {
		cur = r.txt(t.accent, m.cursorMark(true))
	}
	switch fl.kind {
	case fkBool:
		cell := r.txt(t.muted, "[ ]")
		if fl.on {
			cell = r.bold(t.accent, "[x]") + r.txt(t.sub, " on")
		}
		return r.hit(hitAct{kind: hitCell, n: idx, n2: -1}, cell)
	case fkChoice:
		cell := r.bold(t.accent, "‹ "+fl.choices[max(fl.choice, 0)]+" ›")
		if fl.choice < 0 {
			cell = r.txt(t.muted, "‹ unset ›")
		}
		return r.hit(hitAct{kind: hitCell, n: idx, n2: -1}, cell)
	case fkServices:
		return f.servicesCell(r, idx, fl, sel, room)
	}
	if fl.text == "" && !sel {
		def := ""
		if fl.def != "" && fl.def != "0" && fl.def != "[]" {
			def = "default " + fl.def
		}
		return r.txt(t.faint, def)
	}
	return r.txt(t.fg, ansi.Truncate(fl.text, room-1, t.ch("…", "~"))) + cur
}

func (f formState) servicesCell(r rend, idx int, fl formField, sel bool, room int) string {
	t := r.t
	var parts []string
	start := max(fl.sub-2, 0)
	if !sel {
		start = 0
	}
	for sel && start < fl.sub {
		need := 0
		if start > 0 {
			need = 2 // the "… " prefix
		}
		for _, s := range f.services[start : fl.sub+1] {
			need += w(s) + 4 // mark + space + name, plus the 2-cell separator
		}
		if need <= room {
			break
		}
		start++
	}
	used := 0
	if start > 0 {
		parts = append(parts, r.txt(t.muted, "… "))
		used += 2
	}
	for i := start; i < len(f.services); i++ {
		mark := r.txt(t.muted, t.ch("○", "."))
		if fl.marks[f.services[i]] {
			mark = r.bold(t.accent, t.ch("◉", "x"))
		}
		name := f.services[i]
		cell := mark + r.sp(1)
		if sel && i == fl.sub {
			cell += r.bold(t.accent, name)
		} else {
			cell += r.txt(t.fg, name)
		}
		if used+w(cell)+2 > room {
			parts = append(parts, r.txt(t.muted, "…"))
			break
		}
		parts = append(parts, r.hit(hitAct{kind: hitCell, n: idx, n2: i + 1}, cell))
		used += w(cell) + 2
	}
	return strings.Join(parts, r.sp(2))
}

// fingerprint is what the form would run: it changes when the user changes a field.
func (f formState) fingerprint() string { return f.preview() }

// preview is the command shown under the fields.
func (f formState) preview() string {
	if f.settings {
		ref := f.ref
		ref.ConfigFiles, ref.Name = nil, ""
		ref.Settings = f.settingsOf()
		return client.ShellJoin(append([]string{"docker", "compose"}, ref.Settings.Args()...)) + " <command>"
	}
	return f.action().CLI(f.ref)
}

// formLayout is the size of the form, the wrapped command and the rows left for fields.
func (m Model) formLayout(f formState) (width, height, rows int, cli []string) {
	width, height = min(m.width-6, 104), min(m.height-2, 44)
	cli = wrapText(f.preview(), width-8)
	if len(cli) > 3 {
		cli = append(cli[:2], cli[2]+" …")
	}
	return width, height, max(height-2-6-len(cli), 3), cli
}

func (f formState) scrolled(rows int) formState {
	if f.cursor < f.top {
		f.top = f.cursor
	}
	if f.cursor >= f.top+rows {
		f.top = f.cursor - rows + 1
	}
	return f
}

func (m Model) viewForm(r rend) string {
	t := r.t
	p := r.with(t.panel)
	f := m.ov.fm
	width, height, rows, cli := m.formLayout(f)
	inner := width - 4
	f = f.scrolled(rows)
	var body []string
	if len(f.fields) == 0 {
		body = append(body, "", p.sp(2)+p.txt(t.sub, "no option: enter runs it"))
	}
	labelW := 26
	for i := f.top; i < len(f.fields) && len(body) < rows; i++ {
		fl := f.fields[i]
		sel := i == f.cursor
		pr := p.rowRend(sel)
		cur := pr.sp(1)
		if sel {
			cur = pr.bold(t.accent, t.ch("▸", ">"))
		}
		name := f.label(fl)
		col := t.fg
		if fl.required {
			name += "*"
		}
		if fl.danger {
			col = t.err
		}
		room := inner - labelW - 4
		val := f.valueCell(pr, m, i, fl, sel, room)
		row := cur + pr.sp(1) + pr.bold(col, padRight(name, labelW)) + val
		body = append(body, p.hit(hitAct{kind: hitCell, n: i}, p.finishRow(row, inner, sel)))
	}
	for len(body) < min(rows, len(f.fields)) {
		body = append(body, "")
	}
	help := ""
	if f.cursor < len(f.fields) {
		help = strings.Join(strings.Fields(f.fields[f.cursor].usage), " ")
	}
	body = append(body, p.sp(1)+p.txt(t.muted, ansi.Truncate(help, inner-2, t.ch("…", "~"))))
	for i, l := range cli {
		lead := p.sp(3)
		if i == 0 {
			lead = p.sp(1) + p.txt(t.faint, "$ ")
		}
		body = append(body, lead+p.txt(t.fg, l))
	}
	note := ""
	switch {
	case f.err != "":
		note = p.bold(t.err, f.err)
	case f.settings:
		note = p.txt(t.muted, "enter applies: the compose file and the containers are read again")
	case f.foreground():
		note = p.txt(t.warn, "runs in the terminal (hand-off): the TUI comes back when it ends")
	case len(f.dangerSet()) > 0:
		note = p.bold(t.err, strings.Join(f.dangerSet(), " ")+": asks before running")
	case f.mutating():
		note = p.txt(t.muted, "changes the project; the output is shown after")
	}
	run := "run"
	if f.settings {
		run = "apply"
	}
	body = append(body, p.sp(1)+note, "", p.footerKeys([][2]string{{"↑↓", "field"}, {"space", "toggle"}, {"←→", "choose"}, {"enter", run}, {"esc", "cancel"}}))
	title := p.bold(t.fg, f.path) + p.txt(t.muted, " · "+f.info.Short)
	if f.settings {
		title = p.bold(t.fg, "Settings") + p.txt(t.muted, " · global flags")
	}
	more := ""
	if len(f.fields) > rows {
		more = fmt.Sprintf("%d/%d", f.cursor+1, len(f.fields))
	}
	if more != "" {
		more = p.txt(t.muted, more)
	}
	return p.box(title, more, body, width, min(height, len(body)+2), t.accent)
}

// clickForm handles a click in the form: a field is selected, a switch flips,
// a choice moves on, a service is marked.
func (m Model) clickForm(a hitAct) (tea.Model, tea.Cmd) {
	f := m.ov.fm
	if a.n >= len(f.fields) {
		return m, nil
	}
	f.cursor = a.n
	fl := &f.fields[a.n]
	switch {
	case a.n2 == -1 && fl.kind == fkBool:
		fl.on = !fl.on
	case a.n2 == -1 && fl.kind == fkChoice:
		fl.choice = cycle(fl.choice, len(fl.choices), 1)
	case a.n2 > 0 && fl.kind == fkServices:
		fl.sub = a.n2 - 1
		toggleService(fl, f.services)
	}
	_, _, rows, _ := m.formLayout(f)
	m.ov.fm = f.scrolled(rows)
	return m, nil
}
