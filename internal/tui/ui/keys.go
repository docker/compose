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
	"net"
	"slices"
	"strconv"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// onKey routes a key press: overlays first, then the current screen.
func (m Model) onKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if k.String() == "ctrl+c" {
		if m.runningOps() > 0 && m.ov.kind != ovQuit {
			m.ov = overlay{kind: ovQuit, vw: m.ov.vw}
			return m, nil
		}
		return m, m.quitCmd()
	}
	if m.ov.kind != ovNone {
		return m.keysOverlay(k)
	}
	typing := m.typing()
	if !typing {
		switch k.String() {
		case "?":
			m.ov = overlay{kind: ovHelp}
			return m, nil
		case ",":
			if m.screen == scrProjects || m.screen == scrCockpit && m.ck != nil && m.ck.have {
				return m.openSettings(), nil
			}
		case "ctrl+p":
			if m.screen == scrProjects || m.screen == scrCockpit && m.ck != nil && m.ck.have {
				return m.openPalette(), nil
			}
		case "q":
			if m.runningOps() > 0 {
				m.ov = overlay{kind: ovQuit}
				return m, nil
			}
			return m, m.quitCmd()
		}
	}
	switch m.screen {
	case scrProjects:
		return m.keysProjects(k)
	case scrBrowser:
		return m.keysBrowser(k)
	case scrCockpit:
		return m.keysCockpit(k)
	}
	return m, nil
}

// typing reports whether a text field of the current screen owns the keyboard (no overlay open).
func (m Model) typing() bool {
	return (m.screen == scrBrowser && m.br.path.on) || (m.screen == scrProjects && m.proj.filter.on) || (m.screen == scrCockpit && m.ck != nil && m.ck.query.on)
}

// pasteSink reports whether a text field is waiting for input, so that a paste can type into it.
func (m Model) pasteSink() bool {
	switch m.ov.kind {
	case ovNone:
		return m.typing()
	case ovPalette:
		return true
	case ovUp:
		return m.ov.up.filtering
	case ovForm:
		f := m.ov.fm
		if len(f.fields) == 0 {
			return false
		}
		k := f.fields[f.cursor].kind
		return k == fkText || k == fkInt || k == fkList
	}
	return false
}

// onPaste types a bracketed paste into the active text field, one rune at a
// time and without control runes; anywhere else a paste is ignored, since its
// runes would be taken for shortcuts.
func (m Model) onPaste(p tea.PasteMsg) (tea.Model, tea.Cmd) {
	if !m.pasteSink() {
		return m, nil
	}
	var cur tea.Model = m
	var cmds []tea.Cmd
	for _, r := range p.Content {
		if unicode.IsControl(r) {
			continue
		}
		var cmd tea.Cmd
		cur, cmd = cur.(Model).onKey(tea.KeyPressMsg{Code: r, Text: string(r)})
		cmds = append(cmds, cmd)
	}
	return cur, tea.Batch(cmds...)
}

func (m Model) quitCmd() tea.Cmd {
	var stop tea.Cmd
	if m.ck != nil {
		stop = m.ck.stopCmd()
	}
	return tea.Sequence(stop, tea.Quit)
}

func (m Model) keysOverlay(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch m.ov.kind {
	case ovHelp:
		maxTop := m.helpMaxTop()
		m.ov.helpTop = min(m.ov.helpTop, maxTop) // the counter never runs past the end
		switch k.String() {
		case "esc", "?", "q", "enter":
			m.ov = overlay{}
		case "up", "k":
			m.ov.helpTop = max(m.ov.helpTop-1, 0)
		case "down", "j":
			m.ov.helpTop = min(m.ov.helpTop+1, maxTop)
		case "pgup":
			m.ov.helpTop = max(m.ov.helpTop-10, 0)
		case "pgdown":
			m.ov.helpTop = min(m.ov.helpTop+10, maxTop)
		}
		return m, nil
	case ovPicker:
		return m.keysPicker(k)
	case ovUp:
		return m.keysUp(k)
	case ovPalette:
		return m.keysPalette(k)
	case ovViewer:
		return m.keysViewer(k)
	case ovForm:
		return m.keysForm(k)
	case ovConfirm:
		return m.keysConfirm(k)
	case ovQuit:
		switch k.String() {
		case "y":
			return m, m.quitCmd()
		case "esc", "n", "q":
			if m.ov.vw.id != 0 { // the quit box was raised over a viewer: back to it
				m.ov.kind = ovViewer
			} else {
				m.ov = overlay{}
			}
		}
		return m, nil
	case ovDiag:
		return m.keysDiag(k)
	case ovCard:
		switch k.String() {
		case "esc", "enter", "q":
			m.ov = overlay{}
			return m, nil
		case "]", "tab", "right":
			return m.cycleTab(1)
		case "[", "shift+tab", "left":
			return m.cycleTab(-1)
		}
		m.ov = overlay{}
		return m.keysCockpit(k)
	}
	return m, nil
}

func (m Model) keysDiag(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	c := m.ck
	switch s := k.String(); s {
	case "esc", "q":
		m.ov = overlay{}
	case "!":
		probs := problemsOf(c.snap)
		if len(probs) > 1 {
			cc := c.clone()
			cc.prob = (cc.prob + 1) % len(probs)
			m.ck = cc
			m.ov.service = probs[cc.prob].service
			return m.askInspect()
		}
	case "U", "u":
		m.ov = overlay{}
		return m.openUp(client.OpUp)
	case "l":
		svc := m.ov.service
		m.ov = overlay{}
		return m.soloLogs(svc), nil
	case "r", "b", "e":
		svc := m.ov.service
		m.ov = overlay{}
		if s == "e" {
			return m.shell(svc)
		}
		if s == "b" {
			return m.applyVerb(client.OpBuild, []string{svc})
		}
		v, _ := verbFor(s)
		return m.applyVerb(v.kind, []string{svc})
	}
	return m, nil
}

// openPort opens the first published port of the service in the browser.
func (m Model) openPort(names []string) (Model, tea.Cmd) {
	if len(names) == 0 {
		return m, nil
	}
	svc, ok := m.ck.snap.Service(names[0])
	if !ok {
		return m, nil
	}
	url := ""
	for _, p := range svc.Ports() {
		if p.Public > 0 {
			url = portURL(p)
			break
		}
	}
	if url == "" {
		return m.toast(svc.Name+" publishes no port", true)
	}
	mm, cmd := m.toast("opening "+url, false)
	return mm, tea.Batch(cmd, openURLCmd(m.opts.OpenURL, url))
}

func portURL(p client.Port) string {
	host := p.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	scheme := "http"
	if p.Target == 443 || p.Public == 443 {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(p.Public))
}

func (m Model) soloLogs(svc string) Model {
	c := m.ck.clone()
	c.scope = map[string]bool{svc: true}
	c.skip, c.follow = 0, true
	m.ck = c
	return m
}

func (m Model) shell(svc string) (tea.Model, tea.Cmd) {
	if why, ok := m.mutable(); !ok {
		return m.toast(why, true)
	}
	cmd, err := m.opts.Client.Shell(m.ck.ref, svc)
	if err != nil {
		return m.toast(err.Error(), true)
	}
	act := client.Action{Command: "exec", Services: []string{svc}, Args: []string{"sh"}}
	return m.handoffCmd(cmd, act.CLI(m.ck.ref), "exec", svc)
}

// keysCockpit handles a key on the project screen.
func (m Model) keysCockpit(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	c := m.ck
	if c.query.on {
		cc := c.clone()
		switch k.String() {
		case "esc":
			cc.query = input{}
		case "enter":
			cc.query.on = false
		default:
			cc.query = cc.query.handle(k)
		}
		cc.skip, cc.follow = 0, true
		m.ck = cc
		return m, nil
	}
	s := k.String()
	if (s == "b" || s == "u" || s == "U") && c.have {
		if s == "b" {
			return m.openUp(client.OpBuild)
		}
		return m.openUp(client.OpUp)
	}
	if v, ok := verbFor(s); ok && c.have {
		return m.openPicker(v)
	}
	n := len(c.snap.Services)
	switch s {
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return m.toggleScopeDigit(int(s[0] - '1')), nil
	case "0":
		cc := c.clone()
		cc.scope, cc.skip, cc.follow = map[string]bool{}, 0, true
		m.ck = cc
	case "]":
		return m.cycleTab(1)
	case "[":
		return m.cycleTab(-1)
	case "tab":
		return m.cyclePane(1), nil
	case "shift+tab":
		return m.cyclePane(-1), nil
	case "right":
		return m.arrow(1)
	case "left":
		return m.arrow(-1)
	case "@":
		if c.have {
			return m.openScope(), nil
		}
	case "!":
		return m.openDiag()
	case "enter":
		if n > 0 && !m.detailsInline() {
			m.ov = overlay{kind: ovCard, service: c.snap.Services[c.focus].Name}
			return m.askInspect()
		}
	case "W":
		if c.have {
			return m.toggleWatch()
		}
	case "D":
		if c.have {
			return m.openConfirm(client.Action{Kind: client.OpDown, Orphans: true})
		}
	case "e":
		if n > 0 {
			return m.shell(c.snap.Services[c.focus].Name)
		}
	case "l":
		if n > 0 {
			return m.soloLogs(c.snap.Services[c.focus].Name), nil
		}
	case "/":
		cc := c.clone()
		cc.query.on = true
		m.ck = cc
	case "f":
		cc := c.clone()
		cc.follow = !cc.follow
		if cc.follow {
			cc.skip = 0
		}
		m.ck = cc
	case "w":
		cc := c.clone()
		cc.wrap = !cc.wrap
		m.ck = cc
	case "t":
		cc := c.clone()
		cc.showTime = !cc.showTime
		m.ck = cc
	case "up", "k":
		return m.scrollLogs(1), nil
	case "down", "j":
		return m.scrollLogs(-1), nil
	case "pgup":
		return m.scrollLogs(max(m.logHeight()-1, 1)), nil
	case "pgdown":
		return m.scrollLogs(-max(m.logHeight()-1, 1)), nil
	case "G", "end":
		cc := c.clone()
		cc.follow, cc.skip = true, 0
		m.ck = cc
	case "esc":
		if c.query.val != "" || len(c.scope) > 0 {
			cc := c.clone()
			cc.query, cc.scope, cc.skip, cc.follow = input{}, map[string]bool{}, 0, true
			m.ck = cc
		}
	case "P":
		return m.leaveCockpit()
	}
	return m, nil
}

func (m Model) scrollLogs(delta int) Model {
	c := m.ck.clone()
	total := c.buf.Count(c.filter())
	c.skip = max(min(c.skip+delta, total-1), 0)
	c.follow = c.skip == 0
	m.ck = c
	return m
}

func (m Model) toggleScopeDigit(i int) Model {
	c := m.ck
	if i >= len(c.snap.Services) {
		return m
	}
	name := c.snap.Services[i].Name
	cc := c.clone()
	sc := cloneSet(cc.scope)
	if sc[name] {
		delete(sc, name)
	} else {
		sc[name] = true
	}
	cc.scope, cc.skip, cc.follow = sc, 0, true
	cc.focus = i
	m.ck = cc
	return m
}

// detailsInline tells whether the terminal shows the details beside the logs.
func (m Model) detailsInline() bool {
	return layoutFor(m.width, m.height) == layWide
}

// activePane is the pane the keys act on: the details only count while shown.
func (m Model) activePane() paneID {
	if m.ck.pane == paneDetails && !m.detailsInline() {
		return paneServices
	}
	return m.ck.pane
}

// cyclePane moves to the next pane (tab) or the previous one (shift+tab).
func (m Model) cyclePane(d int) Model {
	n := 2
	if m.detailsInline() {
		n = 3
	}
	cc := m.ck.clone()
	cc.pane = paneID((int(m.activePane()) + d + n) % n)
	m.ck = cc
	return m
}

// arrow is left (-1) or right (1): another service from the strip, another
// tab from the details, nothing from the logs.
func (m Model) arrow(d int) (tea.Model, tea.Cmd) {
	switch m.activePane() {
	case paneServices:
		return m.moveFocus(d)
	case paneDetails:
		return m.cycleTab(d)
	}
	return m, nil
}

func (m Model) moveFocus(d int) (tea.Model, tea.Cmd) {
	c := m.ck
	n := len(c.snap.Services)
	if n == 0 {
		return m, nil
	}
	cc := c.clone()
	cc.focus = (cc.focus + d + n) % n
	m.ck = cc
	return m, nil // the tick asks the engine once the focus rests: holding an arrow must not ask about every service
}

func (m Model) openDiag() (tea.Model, tea.Cmd) {
	c := m.ck
	probs := problemsOf(c.snap)
	if len(probs) == 0 {
		return m.toast("no problem to diagnose: every service is fine", false)
	}
	cc := c.clone()
	cc.prob = min(cc.prob, len(probs)-1)
	p := probs[cc.prob]
	if i := slices.IndexFunc(c.snap.Services, func(s client.Service) bool { return s.Name == p.service }); i >= 0 {
		cc.focus = i
	}
	m.ck = cc
	m.ov = overlay{kind: ovDiag, service: p.service}
	return m.askInspect()
}

func (m Model) logHeight() int {
	return max(m.height-16, 4)
}

func (m Model) setFocus(i int) (tea.Model, tea.Cmd) {
	cc := m.ck.clone()
	cc.focus = i
	m.ck = cc
	return m, nil // the tick asks the engine once the focus rests
}
