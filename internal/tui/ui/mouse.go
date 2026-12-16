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
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Mouse: click selects, a double click (or a click on a keycap) acts, the wheel
// scrolls, a click outside an overlay closes it. The keyboard is unchanged and
// complete; the mouse only does what a key already does.

const (
	doubleClick = 450 * time.Millisecond
	wheelLines  = 3
)

type lastClick struct {
	x, y int
	at   time.Time
	ov   overlayKind // what was in front: a second click on something else is not a double click
	scr  screenID
}

// parseKey builds the key press a keycap stands for.
func parseKey(s string) tea.KeyPressMsg {
	named := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "up": tea.KeyUp, "down": tea.KeyDown,
		"left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome,
		"end": tea.KeyEnd, "backspace": tea.KeyBackspace,
	}
	if c, ok := named[s]; ok {
		return tea.KeyPressMsg{Code: c}
	}
	if s == "space" {
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	if strings.HasPrefix(s, "ctrl+") && len(s) == 6 {
		return tea.KeyPressMsg{Code: rune(s[5]), Mod: tea.ModCtrl}
	}
	r := []rune(s)
	return tea.KeyPressMsg{Code: r[0], Text: s}
}

// press feeds keys to the model as if they were typed.
func (m Model) press(keys ...string) (Model, tea.Cmd) {
	var cmds []tea.Cmd
	for _, k := range keys {
		mm, cmd := m.onKey(parseKey(k))
		m = mm.(Model)
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

func (m Model) onMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.opts.NoMouse || m.width < minW || m.height < minH {
		return m, nil
	}
	mo := msg.Mouse()
	switch msg.(type) {
	case tea.MouseWheelMsg:
		return m.onWheel(mo)
	case tea.MouseClickMsg:
		switch mo.Button {
		case tea.MouseLeft:
			return m.onClick(mo)
		case tea.MouseRight:
			if m.ov.kind != ovNone && m.canDismiss() { // right click: back
				return m.press("esc")
			}
		}
	}
	return m, nil
}

func (m Model) onClick(mo tea.Mouse) (tea.Model, tea.Cmd) {
	now := m.opts.Clock()
	dbl := m.click.at != (time.Time{}) && m.click.x == mo.X && m.click.y == mo.Y && now.Sub(m.click.at) < doubleClick &&
		m.click.ov == m.ov.kind && m.click.scr == m.screen
	m.click = lastClick{x: mo.X, y: mo.Y, at: now, ov: m.ov.kind, scr: m.screen}
	if dbl {
		m.click = lastClick{}
	}
	act, ok := m.hits.at(mo.X, mo.Y)
	if !ok {
		if m.ov.kind != ovNone && m.canDismiss() { // outside the overlay: close it
			return m.press("esc")
		}
		return m, nil
	}
	return m.dispatch(act, dbl)
}

func (m Model) dispatch(a hitAct, dbl bool) (tea.Model, tea.Cmd) {
	switch a.kind {
	case hitKeys:
		return m.press(a.keys...)
	case hitFocus:
		if m.ck == nil || a.n >= len(m.ck.snap.Services) {
			return m, nil
		}
		mm, cmd := m.setFocus(a.n)
		if dbl {
			return mm.(Model).press("enter")
		}
		return mm, cmd
	case hitTab:
		if m.ck != nil {
			c := m.ck.clone()
			c.tab = a.n
			m.ck = c
			return m.askInspect()
		}
		return m, nil
	case hitCursor, hitCell:
		return m.clickRow(a, dbl)
	}
	return m, nil
}

// clickRow selects row n of the list in front, and acts where a click is enough.
func (m Model) clickRow(a hitAct, dbl bool) (tea.Model, tea.Cmd) {
	switch m.ov.kind {
	case ovPicker:
		m.ov.pk.cursor = a.n
		if dbl {
			return m.press("enter")
		}
	case ovUp:
		d := m.ov.up
		d.cursor = a.n
		m.ov.up = d.toggleAt(a.n) // a click on a service marks it, also while the filter is being typed
	case ovPalette:
		m.ov.pal.cursor = a.n
		return m.press("enter")
	case ovForm:
		return m.clickForm(a)
	case ovNone:
		switch m.screen {
		case scrProjects:
			m.proj.cursor = a.n
			if dbl {
				return m.press("enter")
			}
		case scrBrowser:
			// the file picker moves by keys: as many as rows between the cursor and the click
			key, n := "down", a.n-m.cursorLine()
			if n < 0 {
				key, n = "up", -n
			}
			keys := make([]string, n)
			for i := range keys {
				keys[i] = key
			}
			if dbl {
				keys = append(keys, "enter")
			}
			return m.press(keys...)
		}
	}
	return m, nil
}

func (m Model) onWheel(mo tea.Mouse) (tea.Model, tea.Cmd) {
	up := mo.Button == tea.MouseWheelUp
	if !up && mo.Button != tea.MouseWheelDown {
		return m, nil
	}
	key, n := "down", 1
	if up {
		key = "up"
	}
	switch m.ov.kind {
	case ovViewer:
		n = wheelLines
	case ovHelp:
		n = wheelLines
	case ovNone:
		if m.screen == scrCockpit && m.ck != nil && m.ck.have {
			if up {
				return m.scrollLogs(wheelLines), nil
			}
			return m.scrollLogs(-wheelLines), nil
		}
	case ovConfirm, ovQuit, ovDiag, ovCard:
		return m, nil
	}
	keys := make([]string, n)
	for i := range keys {
		keys[i] = key
	}
	return m.press(keys...)
}

// canDismiss tells whether a stray click may close the overlay: not a command
// that changes the project and still runs in the viewer (closing interrupts
// it), not a form with something typed in it (closing discards it).
func (m Model) canDismiss() bool {
	switch m.ov.kind {
	case ovViewer:
		return !m.ov.vw.running || !m.ov.vw.mutating
	case ovForm:
		return m.ov.fm.fingerprint() == m.ov.fm.opened
	}
	return true
}
