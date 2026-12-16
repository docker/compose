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

// Package ui is the Elm-style Bubble Tea model of the cockpit: Update is
// pure, every effect is a tea.Cmd, and everything it knows about Compose comes
// through client.Client.
package ui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// Theme is the design-system token set (UX_PROPOSALS §1.8).
type Theme struct {
	Dark    bool
	NoColor bool // drop colour: bold, reverse and faint remain
	ASCII   bool // ASCII glyphs and borders (non-UTF-8 locale)

	bg      color.Color
	panel   color.Color
	fg      color.Color
	sub     color.Color
	muted   color.Color
	faint   color.Color
	border  color.Color
	accent  color.Color
	onAcc   color.Color
	focusBg color.Color
	ok      color.Color
	warn    color.Color
	err     color.Color
	errBg   color.Color
	warnBg  color.Color
	okBg    color.Color
	keyBg   color.Color
	svc     [8]color.Color
}

func hex(s string) color.Color { return lipgloss.Color(s) }

// NewTheme returns the dark or light token set.
func NewTheme(dark bool) Theme {
	if dark {
		return Theme{
			Dark: true, bg: hex("#0D1117"), panel: hex("#161B22"), fg: hex("#E6EDF3"), sub: hex("#A3AEBB"),
			muted: hex("#6E7681"), faint: hex("#30363D"), border: hex("#30363D"), accent: hex("#4C8DFF"),
			onAcc: hex("#FFFFFF"), focusBg: hex("#172540"), ok: hex("#56D364"), warn: hex("#E3B341"),
			err: hex("#FF7B72"), errBg: hex("#3A1D21"), warnBg: hex("#3A2E12"), okBg: hex("#12321C"), keyBg: hex("#262C36"),
			svc: [8]color.Color{hex("#79C0FF"), hex("#F778BA"), hex("#D2A8FF"), hex("#56D4DD"), hex("#FFA657"), hex("#A5D6A7"), hex("#FFD580"), hex("#B4A7FF")},
		}
	}
	return Theme{
		bg: hex("#FFFFFF"), panel: hex("#F6F8FA"), fg: hex("#1F2328"), sub: hex("#4B5563"), muted: hex("#8C959F"),
		faint: hex("#D8DEE4"), border: hex("#D0D7DE"), accent: hex("#1D63ED"), onAcc: hex("#FFFFFF"), focusBg: hex("#E3EDFF"),
		ok: hex("#1A7F37"), warn: hex("#9A6700"), err: hex("#CF222E"), errBg: hex("#FFEBE9"), warnBg: hex("#FFF8C5"),
		okBg: hex("#DAFBE1"), keyBg: hex("#EAEEF2"),
		svc: [8]color.Color{hex("#0969DA"), hex("#BF3989"), hex("#8250DF"), hex("#1B7C83"), hex("#BC4C00"), hex("#2F7D32"), hex("#9A6700"), hex("#6639BA")},
	}
}

// dimmed blends every colour towards the background, to render the screen
// behind a modal.
func (t Theme) dimmed() Theme {
	d := t
	k := 0.62
	if !t.Dark {
		k = 0.70
	}
	mix := func(x color.Color) color.Color { return blend(x, t.bg, k) }
	d.fg, d.sub, d.muted, d.faint, d.border = mix(t.fg), mix(t.sub), mix(t.muted), mix(t.faint), mix(t.border)
	d.accent, d.focusBg, d.ok, d.warn, d.err = mix(t.accent), mix(t.focusBg), mix(t.ok), mix(t.warn), mix(t.err)
	d.errBg, d.warnBg, d.okBg, d.keyBg, d.onAcc = mix(t.errBg), mix(t.warnBg), mix(t.okBg), mix(t.keyBg), mix(t.onAcc)
	for i := range d.svc {
		d.svc[i] = mix(t.svc[i])
	}
	return d
}

func blend(a, b color.Color, k float64) color.Color {
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	f := func(x, y uint32) uint8 { return uint8((float64(x>>8)*(1-k) + float64(y>>8)*k) + 0.5) }
	return color.RGBA{R: f(ar, br), G: f(ag, bg), B: f(ab, bb), A: 0xFF}
}

func (t Theme) stateColor(s client.State) color.Color {
	switch s {
	case client.StateHealthy, client.StateRunning, client.StateDone:
		return t.ok
	case client.StateStarting, client.StateRestarting:
		return t.warn
	case client.StateUnhealthy, client.StateFailed:
		return t.err
	case client.StateBuilding:
		return t.accent
	}
	return t.muted
}

// spinnerFrames are the glyphs of a state that is being built; a frame that
// shows none of them has nothing to animate.
const spinnerFrames = "⣾⣽⣻⢿⡿⣟⣯⣷"

// glyph returns the status glyph; colour is never the only signal.
func (t Theme) glyph(s client.State, spin int) string {
	if t.ASCII {
		return map[client.State]string{
			client.StateHealthy: "+", client.StateRunning: "*", client.StateStarting: "~", client.StateRestarting: "@",
			client.StateUnhealthy: "x", client.StateFailed: "x", client.StateExited: "#", client.StatePaused: "=",
			client.StateNotCreated: ".", client.StateBuilding: "~", client.StateDone: "+",
		}[s]
	}
	switch s {
	case client.StateHealthy, client.StateDone:
		return "✔"
	case client.StateRunning:
		return "●"
	case client.StateStarting:
		return "◔"
	case client.StateRestarting:
		return "↻"
	case client.StateUnhealthy, client.StateFailed:
		return "✗"
	case client.StateExited:
		return "■"
	case client.StatePaused:
		return "‖"
	case client.StateBuilding:
		return string([]rune(spinnerFrames)[spin%8])
	}
	return "·"
}

// ch picks the Unicode or the ASCII form of a decoration.
func (t Theme) ch(uni, ascii string) string {
	if t.ASCII {
		return ascii
	}
	return uni
}

func (t Theme) rule() string { return t.ch("─", "-") }

func repeat(s string, n int) string { return strings.Repeat(s, max(n, 0)) }
