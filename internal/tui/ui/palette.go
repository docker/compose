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
	"sort"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The command palette (ctrl+p): every action of the screen, by name, with the
// command or key it stands for. It adds no way to act: choosing an item calls
// what the key would have called, so confirmations, read-only mode and
// every guard apply unchanged.

type palMode int

const (
	palKey     palMode = iota // press a key of the screen
	palVerb                   // a verb on one service
	palFocus                  // move the focus to a service
	palSolo                   // solo the logs of a service
	palProject                // open a project of the list
	palCommand                // any command of the CLI: its form, or its output
)

type palItem struct {
	label string
	hint  string // the command it runs, or the key it stands for
	mode  palMode
	key   string
	verb  client.OpKind
	name  string // service or project
}

// formPath is the command whose form tab opens for the item, "" when it has none.
func (it palItem) formPath() string {
	switch it.mode {
	case palCommand:
		return it.name
	case palVerb:
		switch it.verb {
		case client.OpRestart, client.OpStop, client.OpStart, client.OpPause, client.OpUnpause, client.OpKill, client.OpRemove:
			return string(it.verb)
		}
	case palKey:
		switch it.key {
		case "U":
			return "up"
		case "D":
			return "down"
		case "W":
			return "watch"
		}
	}
	return ""
}

type palette struct {
	items  []palItem
	query  string
	cursor int
}

// matches returns the items matching the query, best first. Each word of the
// query must be a subsequence of the label; word starts and runs score higher.
func (p palette) matches() []palItem {
	words := strings.Fields(strings.ToLower(p.query))
	if len(words) == 0 {
		return p.items
	}
	type scored struct {
		it    palItem
		score int
		idx   int
	}
	var out []scored
	for i, it := range p.items {
		label := strings.ToLower(it.label)
		total, ok := 0, true
		for _, w := range words {
			s, hit := fuzzy(label, w)
			if !hit {
				ok = false
				break
			}
			total += s
		}
		if ok {
			if k := client.Dispositions[it.name].Key; it.mode == palCommand && k != "U" && k != "D" && k != "W" && strings.HasPrefix(label, words[0]+" ") {
				total += 30 // typing the name of a command goes to that command (up, down, watch keep their own entries first)
			}
			out = append(out, scored{it, total, i})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	res := make([]palItem, len(out))
	for i, s := range out {
		res[i] = s.it
	}
	return res
}

// fuzzy scores word as a subsequence of s (both lower case).
func fuzzy(s, word string) (int, bool) {
	rs := []rune(s)
	score, pos, prev := 0, 0, -2
	for _, c := range word {
		found := false
		for pos < len(rs) {
			if rs[pos] == c {
				found = true
				score += 1
				if pos == 0 || !unicode.IsLetter(rs[pos-1]) && !unicode.IsDigit(rs[pos-1]) {
					score += 4 // start of a word
				}
				if pos == prev+1 {
					score += 3 // a run
				}
				prev = pos
				pos++
				break
			}
			pos++
		}
		if !found {
			return 0, false
		}
	}
	if strings.HasPrefix(s, word) {
		score += 6
	}
	return score - len(rs)/8, true
}

// commandItems offers every command of the CLI the TUI can run.
func commandItems(ref client.Ref) []palItem {
	var items []palItem
	for _, c := range client.Inventory {
		d, ok := client.ByPath(c.Path)
		if !ok || c.Path == "" || (d.Exec != client.ExecViewer && d.Exec != client.ExecForm && d.Exec != client.ExecHandoff) {
			continue
		}
		a := client.Action{Command: c.Path}
		for _, p := range d.Pos {
			if p.Required {
				a.Args = append(a.Args, p.Name)
			}
		}
		items = append(items, palItem{label: c.Path + " — " + c.Short, hint: a.CLI(ref), mode: palCommand, name: c.Path})
	}
	return items
}

func (m Model) paletteItems() []palItem {
	items := m.paletteBase()
	items = append(items, palItem{label: "settings — profiles, env files, dry-run…", hint: ",", key: ","})
	return append(items, commandItems(m.refNow())...)
}

func (m Model) paletteBase() []palItem {
	if m.screen == scrProjects {
		items := []palItem{
			{label: "browse for a compose file", hint: "o", key: "o"},
			{label: "filter the projects", hint: "/", key: "/"},
			{label: "refresh the list", hint: "r", key: "r"},
			{label: "help", hint: "?", key: "?"},
		}
		for _, r := range m.proj.rows {
			items = append(items, palItem{label: "open " + r.sum.Ref.Name, hint: r.sum.Status, mode: palProject, name: r.sum.Ref.Name})
		}
		return items
	}
	c := m.ck
	ref := c.ref
	items := []palItem{
		{label: "up — start the stack", hint: client.Action{Kind: client.OpUp}.CLI(ref), key: "U"},
		{label: "up… — choose services, build, pull", hint: "u", key: "u"},
		{label: "build… — choose services to rebuild", hint: "b", key: "b"},
		{label: "down — stop and remove the project", hint: client.Action{Kind: client.OpDown, Orphans: true}.CLI(ref), key: "D"},
		{label: "watch on / off", hint: "docker compose watch", key: "W"},
		{label: "diagnose the focused problem", hint: "!", key: "!"},
		{label: "details of the focused service", hint: "enter", key: "enter"},
		{label: "next tab of the focus card", hint: "]", key: "]"},
		{label: "logs: follow on / off", hint: "f", key: "f"},
		{label: "logs: wrap long lines on / off", hint: "w", key: "w"},
		{label: "logs: timestamps on / off", hint: "t", key: "t"},
		{label: "logs: search", hint: "/", key: "/"},
		{label: "logs: pick the services shown", hint: "@", key: "@"},
		{label: "logs: all services", hint: "0", key: "0"},
		{label: "back to the project list", hint: "P", key: "P"},
		{label: "help", hint: "?", key: "?"},
	}
	for _, svc := range c.snap.Services {
		if svc.Disabled {
			continue
		}
		items = append(items,
			palItem{label: "focus " + svc.Name, hint: "←→", mode: palFocus, name: svc.Name},
			palItem{label: "solo the logs of " + svc.Name, hint: "l", mode: palSolo, name: svc.Name})
		for _, v := range verbs {
			kind, label := v.kind, v.label
			if kind == client.OpPause && svc.State() == client.StatePaused {
				kind, label = client.OpUnpause, "unpause"
			}
			act := client.Action{Kind: kind, Services: []string{svc.Name}}
			hint := act.CLI(ref)
			if kind == opOpen {
				hint = "o"
			}
			items = append(items, palItem{label: label + " " + svc.Name, hint: hint, mode: palVerb, verb: kind, name: svc.Name})
		}
		items = append(items, palItem{label: "build " + svc.Name, hint: client.Action{Kind: client.OpBuild, Services: []string{svc.Name}}.CLI(ref), mode: palVerb, verb: client.OpBuild, name: svc.Name})
	}
	return items
}

func (m Model) openPalette() Model {
	m.ov = overlay{kind: ovPalette, pal: palette{items: m.paletteItems()}}
	return m
}

func (m Model) keysPalette(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := m.ov.pal
	vis := p.matches()
	switch s := k.String(); s {
	case "esc", "ctrl+p":
		m.ov = overlay{}
		return m, nil
	case "up", "ctrl+k":
		p.cursor = max(p.cursor-1, 0)
	case "tab":
		if p.cursor < len(vis) && vis[p.cursor].formPath() != "" {
			it := vis[p.cursor]
			m.ov = overlay{}
			if it.mode == palVerb {
				return m.openFormWith(it.formPath(), func(f *formState) {
					if fl := f.fieldAt("SERVICE"); fl != nil && fl.marks != nil {
						fl.marks[it.name] = true
					}
				})
			}
			return m.openCommand(it.formPath(), true)
		}
		p.cursor = min(p.cursor+1, max(len(vis)-1, 0))
	case "down", "ctrl+n":
		p.cursor = min(p.cursor+1, max(len(vis)-1, 0))
	case "backspace":
		if r := []rune(p.query); len(r) > 0 {
			p.query, p.cursor = string(r[:len(r)-1]), 0
		}
	case "ctrl+u":
		p.query, p.cursor = "", 0
	case "enter":
		if p.cursor >= len(vis) {
			return m, nil
		}
		m.ov = overlay{}
		return m.runPalette(vis[p.cursor])
	case "space":
		p.query, p.cursor = p.query+" ", 0
	default:
		if k.Text != "" && !strings.ContainsAny(k.Text, "\x1b\r\n") {
			p.query, p.cursor = p.query+k.Text, 0
		}
	}
	m.ov.pal = p
	return m, nil
}

// keyFor builds the key press a palette item stands for.
func keyFor(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	}
	r := []rune(s)
	return tea.KeyPressMsg{Code: r[0], Text: s}
}

func (m Model) runPalette(it palItem) (tea.Model, tea.Cmd) {
	switch it.mode {
	case palVerb:
		if why, ok := m.mutable(); !ok && it.verb != opOpen {
			return m.toast(why, true)
		}
		return m.applyVerb(it.verb, []string{it.name})
	case palFocus:
		for i, s := range m.ck.snap.Services {
			if s.Name == it.name {
				return m.setFocus(i)
			}
		}
	case palSolo:
		return m.soloLogs(it.name), nil
	case palCommand:
		return m.openCommand(it.name, false)
	case palProject:
		for _, r := range m.proj.rows {
			if r.sum.Ref.Name == it.name {
				return m.openRow(r)
			}
		}
	default:
		if it.key == "," {
			return m.openSettings(), nil
		}
		if m.screen == scrProjects {
			return m.keysProjects(keyFor(it.key))
		}
		if it.key == "?" {
			m.ov = overlay{kind: ovHelp}
			return m, nil
		}
		return m.keysCockpit(keyFor(it.key))
	}
	return m, nil
}

func (m Model) viewPalette(r rend) string {
	t := r.t
	p := r.with(t.panel)
	pal := m.ov.pal
	width := min(m.width-8, 86)
	vis := pal.matches()
	rows := max(min(m.height-10, 14), 4)
	first := 0
	if pal.cursor >= rows {
		first = pal.cursor - rows + 1
	}
	body := []string{"", p.sp(1) + p.bold(t.accent, t.ch("›", ">")) + p.sp(1) + p.txt(t.fg, pal.query) + p.txt(t.accent, t.ch("▏", "_"))}
	if pal.query == "" {
		body[1] += p.txt(t.muted, "type: an action or a service — “rst api”, “logs db”, “down”")
	}
	body = append(body, "")
	for i := first; i < len(vis) && i < first+rows; i++ {
		it := vis[i]
		sel := i == pal.cursor
		pr := p.rowRend(sel)
		cur := pr.sp(1)
		if sel {
			cur = pr.bold(t.accent, t.ch("▸", ">"))
		}
		left := cur + pr.sp(1) + pr.txt(t.fg, it.label)
		line := pr.lr(left, pr.txt(t.muted, it.hint), width-4)
		body = append(body, p.hit(hitAct{kind: hitCursor, n: i}, p.finishRow(line, width-4, sel)))
	}
	if len(vis) == 0 {
		body = append(body, p.sp(2)+p.txt(t.muted, "nothing matches “"+pal.query+"”"))
	}
	more := ""
	if len(vis) > rows {
		more = "  " + itoa(len(vis)) + " matches"
	}
	body = append(body, "", p.footerKeys([][2]string{{"enter", "run"}, {"tab", "flags"}, {"↑↓", "move"}, {"ctrl+u", "clear"}, {"esc", "close"}})+p.txt(t.muted, more))
	return p.box(p.bold(t.fg, "Command palette"), p.txt(t.muted, "ctrl+p"), body, width, len(body)+2, t.accent)
}
