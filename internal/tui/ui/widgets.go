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
	"image/color"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// rend renders with a theme and an optional fill (background) colour applied
// to every segment, so that surfaces such as chips, banners and modals are
// painted without holes.
type rend struct {
	t    Theme
	fill color.Color
	reg  *hitReg // what is clickable in this frame (nil: nothing is marked)
}

func (r rend) with(fill color.Color) rend { r.fill = fill; return r }

func (r rend) st(fg color.Color) lipgloss.Style {
	s := lipgloss.NewStyle().Foreground(fg)
	if r.fill != nil {
		s = s.Background(r.fill)
	}
	return s
}

func (r rend) txt(fg color.Color, s string) string  { return r.st(fg).Render(s) }
func (r rend) bold(fg color.Color, s string) string { return r.st(fg).Bold(true).Render(s) }
func (r rend) sp(n int) string {
	if n <= 0 {
		return ""
	}
	return r.st(r.t.fg).Render(strings.Repeat(" ", n))
}

// w is the display width of s.
func w(s string) int { return lipgloss.Width(s) }

// pad truncates or pads s to exactly width cells.
func (r rend) pad(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if w(s) > width {
		s = ansi.Truncate(s, width, r.t.ch("…", "~"))
	}
	return s + r.sp(width-w(s))
}

// lr places left and right in width cells, truncating left if needed.
func (r rend) lr(left, right string, width int) string {
	rw := w(right)
	if rw >= width {
		return r.pad(right, width)
	}
	return r.pad(left, width-rw) + right
}

func (r rend) hrule(width int, col color.Color) string {
	return r.txt(col, repeat(r.t.rule(), width))
}

// rowRend returns the renderer for a row: selected rows are painted on the
// focus background.
func (r rend) rowRend(selected bool) rend {
	if selected && !r.t.NoColor {
		return r.with(r.t.focusBg)
	}
	return r
}

// finishRow pads a row to width; without colour a selected row is shown in
// reverse video, so selection never relies on colour alone.
func (r rend) finishRow(s string, width int, selected bool) string {
	s = r.pad(s, width)
	if selected && r.t.NoColor {
		return lipgloss.NewStyle().Reverse(true).Bold(true).Render(ansi.Strip(s))
	}
	return s
}

type borders struct{ tl, tr, bl, br, h, v string }

func (r rend) borders() borders {
	if r.t.ASCII {
		return borders{"+", "+", "+", "+", "-", "|"}
	}
	return borders{"╭", "╮", "╰", "╯", "─", "│"}
}

// box draws a rounded panel with a title embedded in the top border and an
// optional right-hand title; body lines are padded or clipped to the interior.
func (r rend) box(title, rtitle string, body []string, width, height int, bc color.Color) string {
	bd := r.borders()
	inner := width - 2
	b := func(s string) string { return r.txt(bc, s) }
	tw, rtw := w(title), w(rtitle)
	top := b(bd.tl+bd.h) + r.sp(1) + title + r.sp(1)
	used := 3 + tw + 1
	if rtitle != "" {
		fill := inner - (used - 1) - (rtw + 2) - 1
		top += b(repeat(bd.h, max(fill, 1))) + r.sp(1) + rtitle + r.sp(1) + b(bd.h+bd.tr)
	} else {
		top += b(repeat(bd.h, max(inner-(used-1), 1))) + b(bd.tr)
	}
	if w(top) > width {
		top = ansi.Truncate(top, width-1, "") + b(bd.tr)
	}
	var sb strings.Builder
	sb.WriteString(top)
	for i := 0; i < height-2; i++ {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		sb.WriteString("\n" + b(bd.v) + r.sp(1) + r.pad(line, inner-2) + r.sp(1) + b(bd.v))
	}
	sb.WriteString("\n" + b(bd.bl+repeat(bd.h, inner)+bd.br))
	return sb.String()
}

func (r rend) keycap(k string) string {
	s := lipgloss.NewStyle().Foreground(r.t.fg).Bold(true)
	if r.t.NoColor {
		return "[" + s.Render(k) + "]"
	}
	return s.Background(r.t.keyBg).Render(" " + k + " ")
}

// keyHint is one footer entry. Lower prio drops last.
type keyHint struct {
	key, label string
	prio       int
	group      int
}

func (r rend) hint(h keyHint, caps bool) string {
	if caps {
		return r.hitKey(h.key, r.keycap(h.key)+r.txt(r.t.sub, " "+h.label))
	}
	return r.hitKey(h.key, r.bold(r.t.accent, h.key)+r.txt(r.t.sub, " "+h.label))
}

// footer lays the hints out on one line, dropping the lowest priorities
// first so that the line is never truncated; "?" and "q" stay last to go.
func (r rend) footer(hints []keyHint, width int) string {
	for _, caps := range []bool{true, false} {
		keep := make([]bool, len(hints))
		for i := range keep {
			keep[i] = true
		}
		for {
			s := r.joinHints(hints, keep, caps)
			if w(s) <= width-1 {
				return r.pad(r.sp(1)+s, width)
			}
			worst, wp := -1, -1
			for i, h := range hints {
				if keep[i] && h.prio > wp {
					worst, wp = i, h.prio
				}
			}
			if worst < 0 || wp == 0 {
				break
			}
			keep[worst] = false
		}
		if !caps {
			break
		}
	}
	// Only the must-keep hints remain; they always fit in 80 columns.
	keep := make([]bool, len(hints))
	for i, h := range hints {
		keep[i] = h.prio == 0
	}
	return r.pad(r.sp(1)+r.joinHints(hints, keep, false), width)
}

func (r rend) joinHints(hints []keyHint, keep []bool, caps bool) string {
	var parts []string
	sep := r.sp(1)
	if caps {
		sep = r.sp(2)
	}
	lastGroup := -1
	for i, h := range hints {
		if !keep[i] {
			continue
		}
		if lastGroup >= 0 && h.group != lastGroup {
			parts = append(parts, r.txt(r.t.faint, r.t.ch("│", "|")))
		}
		lastGroup = h.group
		parts = append(parts, r.hint(h, caps))
	}
	return strings.Join(parts, sep)
}

func (r rend) pill(label, value string, bg, fg color.Color) string {
	if r.t.NoColor {
		return "[" + label + " " + value + "]"
	}
	lbl := lipgloss.NewStyle().Background(bg).Foreground(fg).Render(" " + label + " ")
	val := lipgloss.NewStyle().Background(bg).Foreground(fg).Bold(true).Render(value + " ")
	return lbl + val
}

func (r rend) progress(frac float64, width int) string {
	frac = max(0, min(frac, 1))
	filled := int(frac*float64(width) + 0.5)
	grad := lipgloss.Blend1D(max(width, 2), r.t.accent, r.t.svc[2])
	full, cur, rest := "━", "╺", "━"
	if r.t.ASCII {
		full, cur, rest = "#", ">", "."
	}
	var sb strings.Builder
	for i := 0; i < width; i++ {
		switch {
		case i < filled:
			sb.WriteString(r.txt(grad[i], full))
		case i == filled:
			sb.WriteString(r.txt(r.t.faint, cur))
		default:
			sb.WriteString(r.txt(r.t.faint, rest))
		}
	}
	return sb.String()
}

func padRight(s string, width int) string {
	n := w(s)
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}

// titledRule is the borderless section rule used by the compact layout.
func (r rend) titledRule(title, right string, width int) string {
	t := r.t
	l := r.txt(t.faint, r.t.rule()+" ") + title + r.sp(1)
	rr := r.sp(1) + right + r.txt(t.faint, " "+r.t.rule())
	return l + r.hrule(width-w(l)-w(rr), t.faint) + rr
}

// splice puts modal over base, centred (a hand-rolled splice keeps the
// base styles intact).
func splice(base, modal string, width, height int) string {
	mw, mh := lipgloss.Width(modal), lipgloss.Height(modal)
	x, y := max((width-mw)/2, 0), max((height-mh)/2, 0)
	bl := strings.Split(base, "\n")
	for i, m := range strings.Split(modal, "\n") {
		row := y + i
		if row < 0 || row >= len(bl) {
			continue
		}
		left := ansi.Truncate(bl[row], x, "")
		left += strings.Repeat(" ", max(x-w(left), 0))
		right := ansi.TruncateLeft(bl[row], x+mw, "")
		bl[row] = left + "\x1b[m" + m + "\x1b[m" + right
	}
	return strings.Join(bl, "\n")
}

func itoa(n int) string { return strconv.Itoa(n) }
