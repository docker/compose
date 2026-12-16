// Copyright 2026 Docker Compose CLI authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/docker/compose/v5/internal/tui/client"
)

// upDialog is the "up" dialog behind `U` (and `u`) and `b`: which services, build or
// not, pull or not — and the exact command it will run.
type upDialog struct {
	kind      client.OpKind
	title     string
	items     []upItem
	cursor    int
	marks     map[string]bool
	build     client.BuildMode
	pull      client.PullMode
	filter    string
	filtering bool
	// options of `up` that are not the build or the pull: r --force-recreate,
	// d --no-deps, o --remove-orphans, w --wait
	recreate, noDeps, orphans, wait bool
	// cursorIsTarget: nothing marked means the service under the cursor (b on a
	// running stack); otherwise it means every service (up, or a stack not created yet).
	cursorIsTarget bool
}

type upItem struct {
	pickItem
	image string
	built bool
}

func (d upDialog) visible() []upItem {
	if d.filter == "" {
		return d.items
	}
	q := strings.ToLower(d.filter)
	var out []upItem
	for _, it := range d.items {
		if strings.Contains(strings.ToLower(it.name), q) {
			out = append(out, it)
		}
	}
	return out
}

// targets returns the services the action applies to; nil means all of them.
func (d upDialog) targets() []string {
	var names []string
	for _, it := range d.items {
		if d.marks[it.name] {
			names = append(names, it.name)
		}
	}
	if len(names) == 0 && d.cursorIsTarget {
		if vis := d.visible(); d.cursor < len(vis) {
			return []string{vis[d.cursor].name}
		}
	}
	if len(names) == len(d.items) {
		return nil
	}
	return names
}

// runnable is false when enter would have nothing to act on: the service
// under the cursor was asked for and the filter hides every service.
func (d upDialog) runnable() bool {
	if len(d.marks) == 0 && d.cursorIsTarget {
		return d.cursor < len(d.visible())
	}
	return len(d.items) > 0
}

func (d upDialog) action() client.Action {
	kind := d.kind
	if d.recreate {
		kind = client.OpRecreate
	}
	if d.generic() {
		return d.genericAction()
	}
	return client.Action{Kind: kind, Services: d.targets(), Build: d.build, Pull: d.pull}
}

// generic: an option the SDK path does not take (--no-deps, --remove-orphans,
// --wait) makes the dialog run the classic command, in the viewer, like the form.
func (d upDialog) generic() bool { return d.noDeps || d.orphans || d.wait }

func (d upDialog) genericAction() client.Action {
	a := client.Action{Command: "up", Kind: client.OpUp, Services: d.targets(), Flags: []client.FlagValue{{Name: "detach"}}}
	flag := func(name string, vals ...string) {
		a.Flags = append(a.Flags, client.FlagValue{Name: name, Values: vals})
	}
	switch {
	case d.kind == client.OpBuild && d.build == client.BuildDefault, d.build == client.BuildAlways:
		flag("build")
	case d.build == client.BuildNever:
		flag("no-build")
	}
	if d.pull != client.PullDefault {
		flag("pull", string(d.pull))
	}
	for _, o := range []struct {
		on   bool
		name string
	}{{d.recreate, "force-recreate"}, {d.noDeps, "no-deps"}, {d.orphans, "remove-orphans"}, {d.wait, "wait"}} {
		if o.on {
			flag(o.name)
		}
	}
	return a
}

// cycleBuild steps through the build modes. The build… dialog is a rebuild:
// it never goes back to "missing images only", which would still say --build.
func (d upDialog) cycleBuild() upDialog {
	switch {
	case d.build == client.BuildDefault:
		d.build = client.BuildAlways
	case d.build == client.BuildAlways:
		d.build = client.BuildNever
	case d.kind == client.OpBuild:
		d.build = client.BuildAlways
	default:
		d.build = client.BuildDefault
	}
	return d
}

func (d upDialog) cyclePull() upDialog {
	switch d.pull {
	case client.PullDefault:
		d.pull = client.PullAlways
	case client.PullAlways:
		d.pull = client.PullMissing
	case client.PullMissing:
		d.pull = client.PullNever
	default:
		d.pull = client.PullDefault
	}
	return d
}

// markAll marks every visible service, or clears the marks when they all are.
func (d upDialog) markAll() upDialog {
	vis := d.visible()
	all := len(vis) > 0
	for _, it := range vis {
		if !d.marks[it.name] {
			all = false
		}
	}
	marks := cloneSet(d.marks)
	for _, it := range vis {
		if all {
			delete(marks, it.name)
		} else {
			marks[it.name] = true
		}
	}
	d.marks = marks
	return d
}

// openUp opens the dialog: kind is OpUp (u) or OpBuild (b).
func (m Model) openUp(kind client.OpKind) (Model, tea.Cmd) {
	if why, ok := m.mutable(); !ok {
		return m.toast(why, true)
	}
	c := m.ck
	if c.loadProblem() != "" && !c.snap.Loaded {
		return m.toast("the compose file is invalid: "+firstLine(c.loadProblem()), true)
	}
	if len(c.snap.Services) == 0 {
		return m.toast("no service to act on yet", true)
	}
	d := upDialog{kind: client.OpUp, title: "up › which services?", cursor: c.focus, marks: map[string]bool{}}
	if kind == client.OpBuild {
		d.kind, d.title, d.build = client.OpBuild, "build › which services?", client.BuildAlways
		d.cursorIsTarget = c.snap.HasContainers()
	}
	// what `up` can start: not the services of a profile that is off, not the jobs (r runs those)
	focused := ""
	if c.focus < len(c.snap.Services) {
		focused = c.snap.Services[c.focus].Name
	}
	d.cursor = 0
	for _, svc := range c.snap.Services {
		if svc.Disabled || svc.Job {
			continue
		}
		it := upItem{pickItem: pickItem{name: svc.Name, st: svc.State()}, image: svc.Image, built: svc.Built}
		if len(d.items) < 9 {
			it.num = len(d.items) + 1
		}
		if svc.Name == focused && d.cursorIsTarget {
			d.cursor = len(d.items)
		}
		d.items = append(d.items, it)
	}
	if len(d.items) == 0 {
		return m.toast("no service that up can start (the others are jobs or off by a profile)", true)
	}
	if d.cursorIsTarget && d.cursor == 0 && focused != "" && d.items[0].name != focused {
		d.cursorIsTarget = false // the focus is on a job or a disabled service: nothing is implied, mark or take all
	}
	m.ov = overlay{kind: ovUp, up: d}
	return m, nil
}

func (m Model) keysUp(k tea.KeyPressMsg) (Model, tea.Cmd) {
	d := m.ov.up
	s := k.String()
	if d.filtering {
		m.ov.up = d.filterKey(k)
		return m, nil
	}
	vis := d.visible()
	switch s {
	case "esc":
		m.ov = overlay{}
		return m, nil
	case "up", "ctrl+p", "k":
		d.cursor = max(d.cursor-1, 0)
	case "down", "ctrl+n", "j":
		d.cursor = min(d.cursor+1, max(len(vis)-1, 0))
	case "space":
		if d.cursor < len(vis) {
			marks := cloneSet(d.marks)
			if name := vis[d.cursor].name; marks[name] {
				delete(marks, name)
			} else {
				marks[name] = true
			}
			d.marks = marks
		}
	case "a", "*", "ctrl+a":
		d = d.markAll()
	case "n":
		d.marks = map[string]bool{}
	case "r":
		d.recreate = !d.recreate
	case "d":
		d.noDeps = !d.noDeps
	case "o":
		d.orphans = !d.orphans
	case "w":
		d.wait = !d.wait
	case "b":
		d = d.cycleBuild()
	case "p":
		d = d.cyclePull()
	case "/":
		d.filtering = true
	case "f":
		act := d.action()
		return m.openFormWith("up", func(f *formState) {
			for _, s := range act.Services {
				if fl := f.fieldAt("SERVICE"); fl != nil && fl.marks != nil {
					fl.marks[s] = true
				}
			}
			f.setBool("build", d.build == client.BuildAlways || d.kind == client.OpBuild && d.build == client.BuildDefault)
			f.setBool("no-build", d.build == client.BuildNever)
			f.setBool("force-recreate", d.recreate)
			f.setBool("no-deps", d.noDeps)
			f.setBool("remove-orphans", d.orphans)
			f.setBool("wait", d.wait)
			if fl := f.field("pull"); fl != nil && d.pull != client.PullDefault {
				fl.choice = slices.Index(fl.choices, string(d.pull))
			}
		})
	case "enter":
		if !d.runnable() {
			return m.toast("no service matches the filter: nothing to run", true)
		}
		m.ov = overlay{}
		if d.generic() {
			if why, ok := m.mutable(); !ok {
				return m.toast(why, true)
			}
			return m.openViewer(d.action(), true)
		}
		return m.runAction(d.action())
	default:
		d = d.markDigit(s)
	}
	m.ov.up = d
	return m, nil
}

func buildModeLabel(b client.BuildMode) string {
	switch b {
	case client.BuildAlways:
		return "always (rebuild what has a build section)"
	case client.BuildNever:
		return "never (--no-build)"
	}
	return "missing images only"
}

func pullModeLabel(p client.PullMode) string {
	switch p {
	case client.PullAlways:
		return "always (fetch newer images)"
	case client.PullMissing:
		return "missing (only what is absent)"
	case client.PullNever:
		return "never (local images only)"
	}
	return "per service (its pull_policy)"
}

func (m Model) viewUp(r rend) string {
	t := r.t
	p := r.with(t.panel)
	d := m.ov.up
	width := min(m.width-8, 78)
	vis := d.visible()
	body := []string{""}
	mode := func(key, name, val string, set bool) string {
		col := t.sub
		if set {
			col = t.accent
		}
		return p.hitKey(key, p.sp(1)+p.keycap(key)+p.sp(1)+p.txt(t.muted, padRight(name, 6))+p.bold(col, "‹ "+val+" ›"))
	}
	opt := func(on bool, key, label string) string {
		box := p.txt(t.muted, "[ ]")
		if on {
			box = p.bold(t.accent, "[x]")
		}
		return p.hitKey(key, box+p.sp(1)+p.bold(t.accent, key)+p.sp(1)+p.txt(t.fg, label))
	}
	body = append(body, mode("b", "build", buildModeLabel(d.build), d.build != client.BuildDefault), mode("p", "pull", pullModeLabel(d.pull), d.pull != client.PullDefault),
		p.sp(1)+opt(d.recreate, "r", "recreate")+p.sp(2)+opt(d.noDeps, "d", "no-deps")+p.sp(2)+opt(d.orphans, "o", "orphans")+p.sp(2)+opt(d.wait, "w", "wait"), "")
	act := d.action()
	cli := wrapText(act.CLI(m.ck.ref), width-8)
	// services: a window around the cursor, so that a large project still fits
	maxRows := max(min(m.height-18, 12)-(len(cli)-1), 3)
	first := 0
	if d.cursor >= maxRows {
		first = d.cursor - maxRows + 1
	}
	if first > 0 {
		body = append(body, p.sp(3)+p.txt(t.muted, fmt.Sprintf("↑ %d more", first)))
	}
	for i := first; i < len(vis) && i < first+maxRows; i++ {
		it := vis[i]
		sel := i == d.cursor
		pr := p.rowRend(sel)
		mark := pr.txt(t.muted, t.ch("○", "."))
		if d.marks[it.name] {
			mark = pr.bold(t.accent, t.ch("◉", "x"))
		}
		cur := pr.sp(1)
		if sel {
			cur = pr.bold(t.accent, t.ch("▸", ">"))
		}
		num := pr.sp(2)
		if it.num > 0 && d.filter == "" {
			num = pr.txt(t.muted, itoa(it.num)) + pr.sp(1)
		}
		what := it.image
		if it.built {
			what = "build"
			if it.image != "" {
				what = "build → " + it.image
			}
		}
		state := pr.txt(t.stateColor(it.st), t.glyph(it.st, m.spin)) + pr.sp(1)
		what = ansi.Truncate(what, max(width-34, 8), t.ch("…", "~"))
		cell := cur + pr.sp(1) + mark + pr.sp(1) + num + state + pr.bold(t.fg, padRight(it.name, 16)) + pr.txt(t.muted, what)
		body = append(body, p.hit(hitAct{kind: hitCursor, n: i}, p.finishRow(cell, width-4, sel)))
	}
	if rest := len(vis) - first - maxRows; rest > 0 {
		body = append(body, p.sp(3)+p.txt(t.muted, fmt.Sprintf("↓ %d more", rest)))
	}
	if len(vis) == 0 {
		body = append(body, p.sp(3)+p.txt(t.muted, "no service matches “"+d.filter+"”"))
	}
	body = append(body, "")
	var target string
	switch {
	case !d.runnable():
		target = "none: no service matches the filter"
	case len(act.Services) == 0:
		target = fmt.Sprintf("all %d services", len(d.items))
	case len(d.marks) == 0:
		target = act.Services[0] + " (under the cursor — space marks more, a marks all)"
	default:
		target = fmt.Sprintf("%d of %d marked", len(act.Services), len(d.items))
	}
	filter := ""
	if d.filtering {
		filter = "   " + p.txt(t.fg, "filter: "+d.filter) + p.txt(t.accent, t.ch("▏", "_"))
	} else if d.filter != "" {
		filter = "   " + p.txt(t.muted, "filter: "+d.filter)
	}
	body = append(body, p.sp(1)+p.txt(t.muted, "target ")+p.bold(t.fg, target)+filter)
	for i, l := range cli {
		lead := p.sp(3)
		if i == 0 {
			lead = p.sp(1) + p.txt(t.faint, "$ ")
		}
		body = append(body, lead+p.txt(t.fg, l))
	}
	body = append(body, "", p.footerKeys([][2]string{{"enter", "run"}, {"space", "mark"}, {"a", "all"}, {"n", "none"}, {"/", "find"}, {"f", "more flags"}, {"esc", "cancel"}}))
	return p.box(p.bold(t.fg, d.title), p.txt(t.muted, "u up…  b build"), body, width, len(body)+2, t.accent)
}

// filterKey handles a key while the filter line is being typed.
func (d upDialog) filterKey(k tea.KeyPressMsg) upDialog {
	switch k.String() {
	case "esc":
		d.filter, d.filtering = "", false
	case "enter":
		d.filtering = false
	case "up", "ctrl+p":
		d.cursor = max(d.cursor-1, 0)
	case "down", "ctrl+n":
		d.cursor = min(d.cursor+1, max(len(d.visible())-1, 0))
	case "backspace":
		if r := []rune(d.filter); len(r) > 0 {
			d.filter = string(r[:len(r)-1])
			d.cursor = 0
		}
	default:
		if k.Text != "" {
			d.filter += k.Text
			d.cursor = 0
		}
	}
	return d
}

// markDigit marks the service shown with that number (not while a filter hides the numbers).
func (d upDialog) markDigit(s string) upDialog {
	if len(s) != 1 || s[0] < '1' || s[0] > '9' || d.filter != "" {
		return d
	}
	i := int(s[0] - '1')
	if i >= len(d.items) {
		return d
	}
	marks := cloneSet(d.marks)
	if name := d.items[i].name; marks[name] {
		delete(marks, name)
	} else {
		marks[name] = true
	}
	d.marks = marks
	return d
}

// toggleAt marks or unmarks the n-th visible service.
func (d upDialog) toggleAt(n int) upDialog {
	vis := d.visible()
	if n < 0 || n >= len(vis) {
		return d
	}
	marks := cloneSet(d.marks)
	if name := vis[n].name; marks[name] {
		delete(marks, name)
	} else {
		marks[name] = true
	}
	d.marks = marks
	return d
}
