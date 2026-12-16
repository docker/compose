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
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/logbuf"
)

func (c *cockpit) filter() logbuf.Filter {
	return logbuf.Filter{Services: c.scope, Query: c.query.val}
}

type layoutKind int

const (
	layCompact layoutKind = iota
	layNormal
	layWide
)

func layoutFor(width, height int) layoutKind {
	switch {
	case width < 120 || height < 30:
		return layCompact
	case width >= 180:
		return layWide
	}
	return layNormal
}

func (c *cockpit) view(m Model, r rend) string {
	width, height := m.width, m.height
	lay := layoutFor(width, height)
	var top []string
	top = append(top, c.header(m, r, width, lay == layCompact))
	if lay != layCompact {
		top = append(top, r.sp(width))
	}
	top = append(top, c.strip(m, r, width, lay))
	if lay != layCompact {
		top = append(top, r.sp(width))
	}
	if b := c.banner(m, r, width, lay == layCompact); b != "" {
		top = append(top, b)
		if lay != layCompact {
			top = append(top, r.sp(width))
		}
	} else if lay != layCompact {
		top = append(top, r.pad(c.okLine(r), width), r.sp(width))
	}
	topH := 0
	for _, s := range top {
		topH += lipgloss.Height(s)
	}
	foot := []string{r.footer(c.hints(), width), c.statusLine(m, r, width)}
	if lay == layCompact {
		actH := 3
		logH := max(height-topH-actH-2-1, 3)
		logs := c.logsCompact(m, r, width, logH)
		act := append([]string{r.titledRule(r.bold(r.t.fg, "activity"), r.txt(r.t.muted, "ops + engine events"), width)}, c.activityLines(m, r, width, 2, true)...)
		return strings.Join(append(append(append(top, logs...), act...), foot...), "\n")
	}
	actMax := 7
	if height >= 44 {
		actMax = 9
	}
	actH := min(max(len(c.acts), 2), actMax-2) + 2
	mainH := max(height-topH-actH-2, 6)
	cardW := 0
	if lay == layWide {
		cardW = 74
	}
	logW := width
	if cardW > 0 {
		logW = width - cardW - 1
	}
	mid := c.logPanel(m, r, logW, mainH)
	if cardW > 0 {
		mid = lipgloss.JoinHorizontal(lipgloss.Top, mid, " ", c.focusCard(m, r, cardW, mainH))
	}
	act := c.activityPanel(m, r, width, actH)
	return strings.Join(append(append(top, mid, act), foot...), "\n")
}

// ───────────────────────────── header, strip, banner ─────────────────────────────

func (c *cockpit) header(m Model, r rend, width int, compact bool) string {
	t := r.t
	logo := lipgloss.NewStyle().Background(t.accent).Foreground(t.onAcc).Bold(true).Render(" " + t.ch("◆", "*") + " compose ")
	if t.NoColor {
		logo = r.bold(t.fg, "[compose]")
	}
	left := logo + r.sp(1) + r.bold(t.fg, c.ref.Name)
	cnt := countsOf(c.snap)
	summary := ""
	if c.have {
		summary = r.txt(t.ok, t.glyph(client.StateHealthy, 0)+fmt.Sprintf(" %d", cnt.ok)) + r.sp(1) +
			r.txt(t.ok, t.glyph(client.StateRunning, 0)+fmt.Sprintf(" %d", cnt.running))
		if cnt.starting > 0 {
			summary += r.sp(1) + r.txt(t.warn, t.glyph(client.StateStarting, 0)+fmt.Sprintf(" %d", cnt.starting))
		}
		if cnt.bad > 0 {
			summary += r.sp(1) + r.bold(t.err, t.glyph(client.StateUnhealthy, 0)+fmt.Sprintf(" %d", cnt.bad))
		}
	}
	watch := r.txt(t.muted, t.ch("○", "o")+" watch off")
	if c.watchOn {
		watch = r.bold(t.accent, t.ch("◉", "@")+" watch on")
	}
	if compact {
		left += r.sp(2) + watch
		if summary != "" {
			left += r.txt(t.faint, " "+t.ch("·", ".")+" ") + summary
		}
		eng := r.txt(t.ok, t.ch("●", "*")) + r.txt(t.sub, " engine")
		if !m.engineOK {
			eng = r.bold(t.err, t.ch("✗", "x")+" engine down")
		}
		return r.lr(left, eng+r.sp(1)+r.txt(t.sub, m.now.Format("15:04")+" "), width)
	}
	sep := r.txt(t.faint, "  "+t.ch("│", "|")+"  ")
	right := ""
	if ctx := m.env.Context; ctx != "" {
		right = r.txt(t.muted, "context ") + r.txt(t.sub, ctx) + sep
	}
	if m.engineOK {
		right += r.txt(t.ok, t.ch("●", "*")) + r.txt(t.muted, " engine ")
		if m.env.ServerVersion != "" {
			right += r.txt(t.sub, m.env.ServerVersion)
		}
	} else {
		right += r.bold(t.err, t.ch("✗", "x")+" engine unreachable")
	}
	right += sep + r.txt(t.sub, m.now.Format("15:04:05")+" ")
	// optional parts, in order of importance, while they fit
	optional := []string{sep + watch}
	if summary != "" {
		optional = append(optional, sep+r.txt(t.sub, fmt.Sprintf("%d services  ", cnt.total))+summary)
	}
	if files := baseNames(c.ref.ConfigFiles); files != "" {
		optional = append(optional, sep+r.txt(t.sub, files))
	}
	optional = append(optional, r.sp(2)+r.txt(t.muted, shortPath(c.ref.WorkingDir, m.opts.Home)))
	for _, part := range optional {
		if w(left)+w(part)+w(right)+2 > width {
			continue
		}
		left += part
	}
	return r.lr(left, right, width)
}

func (c *cockpit) detail(m Model, svc client.Service) string {
	st := svc.State()
	since0 := func() string {
		if a, ok := c.seen[svc.Name]; ok && !a.at.IsZero() {
			return " " + since(m.now.Sub(a.at))
		}
		return ""
	}
	switch st {
	case client.StateNotCreated:
		return "not created"
	case client.StateHealthy:
		if len(svc.Containers) > 1 {
			return fmt.Sprintf("healthy %d/%d", countState(svc, client.StateHealthy), len(svc.Containers))
		}
		return "healthy"
	case client.StateRunning:
		s := "running"
		if len(svc.Containers) > 1 {
			s = fmt.Sprintf("running %d/%d", countRunning(svc), len(svc.Containers))
		}
		if ports := svc.Ports(); len(ports) > 0 && len(svc.Containers) == 1 {
			s += fmt.Sprintf(" :%d", ports[0].Public)
		}
		return s
	case client.StateExited:
		return "stopped"
	}
	return st.String() + since0()
}

func countRunning(svc client.Service) int {
	n := 0
	for _, c := range svc.Containers {
		switch c.State {
		case client.StateRunning, client.StateHealthy, client.StateUnhealthy, client.StateStarting:
			n++
		}
	}
	return n
}

func countState(svc client.Service, st client.State) int {
	n := 0
	for _, c := range svc.Containers {
		if c.State == st {
			n++
		}
	}
	return n
}

func (c *cockpit) chip(m Model, r rend, i, width int) string {
	t := r.t
	svc := c.snap.Services[i]
	st := svc.State()
	bc := t.border
	cr := r
	switch {
	case i == c.focus:
		bc = t.accent
		cr = r.with(t.focusBg)
		if t.NoColor {
			cr = r
		}
	case st.Faulty():
		bc = t.err
	case st == client.StateStarting:
		bc = t.warn
	}
	inner := width - 4
	name := cr.txt(t.muted, itoaIf(i)) + cr.sp(1) + cr.bold(t.svc[i%8], svc.Name)
	if len(svc.Containers) > 1 {
		name += cr.txt(t.muted, fmt.Sprintf(" ×%d", len(svc.Containers)))
	}
	mark := ""
	if len(c.scope) > 0 && c.scope[svc.Name] {
		mark = cr.bold(t.accent, t.ch("◉", "x"))
	}
	l1 := cr.lr(name, mark, inner)
	if i == c.focus && t.NoColor {
		l1 = lipgloss.NewStyle().Reverse(true).Bold(true).Render(ansi.Strip(l1)) // selection without colour
	}
	l2 := cr.pad(cr.txt(t.stateColor(st), t.glyph(st, m.spin)+" "+c.detail(m, svc)), inner)
	bd := r.borders()
	b := func(x string) string { return r.txt(bc, x) }
	return b(bd.tl+repeat(bd.h, width-2)+bd.tr) + "\n" + b(bd.v) + cr.sp(1) + l1 + cr.sp(1) + b(bd.v) + "\n" +
		b(bd.v) + cr.sp(1) + l2 + cr.sp(1) + b(bd.v) + "\n" + b(bd.bl+repeat(bd.h, width-2)+bd.br)
}

func itoaIf(i int) string {
	if i < 9 {
		return itoa(i + 1)
	}
	return " "
}

func (c *cockpit) strip(m Model, r rend, width int, lay layoutKind) string {
	t := r.t
	n := len(c.snap.Services)
	if !c.have {
		return r.pad(r.sp(1)+r.txt(t.sub, "reading the project… "+t.glyph(client.StateBuilding, m.spin)), width)
	}
	if n == 0 {
		return r.pad(r.sp(1)+r.txt(t.muted, "no service in this project"), width)
	}
	if lay != layCompact && (width-(n-1))/n >= 20 {
		gap := 1
		cw := (width - gap*(n-1)) / n
		extra := width - (cw*n + gap*(n-1))
		var chips []string
		for i := range c.snap.Services {
			ww := cw
			if i < extra {
				ww++
			}
			chips = append(chips, c.chip(m, r, i, ww))
			if i < n-1 {
				chips = append(chips, strings.Repeat(" \n", 3)+" ")
			}
		}
		return lipgloss.JoinHorizontal(lipgloss.Top, chips...)
	}
	return c.compactStrip(m, r, width)
}

// compactStrip is one line of "N✔name" items, windowed around the focus when
// they do not fit; the problem services are always counted at the end.
func (c *cockpit) compactStrip(m Model, r rend, width int) string {
	t := r.t
	items := make([]string, len(c.snap.Services))
	widths := make([]int, len(items))
	for i, svc := range c.snap.Services {
		cr := r
		if i == c.focus {
			cr = r.with(t.focusBg)
			if t.NoColor {
				cr = r
			}
		}
		it := cr.txt(t.muted, itoaIf(i)) + cr.txt(t.stateColor(svc.State()), t.glyph(svc.State(), m.spin)) + cr.bold(t.svc[i%8], svc.Name)
		if len(svc.Containers) > 1 {
			it += cr.txt(t.muted, fmt.Sprintf("×%d", len(svc.Containers)))
		}
		if i == c.focus {
			it = cr.sp(1) + it + cr.sp(1)
			if t.NoColor {
				it = "[" + it + "]"
			}
		}
		items[i], widths[i] = it, w(it)
	}
	total := 0
	for _, x := range widths {
		total += x + 2
	}
	if total-2 <= width-2 {
		return r.pad(r.sp(1)+strings.Join(items, r.sp(2)), width)
	}
	// window around the focus
	lo, hi := c.focus, c.focus
	used := widths[c.focus]
	for {
		grew := false
		if lo > 0 && used+widths[lo-1]+2 <= width-14 {
			lo--
			used += widths[lo] + 2
			grew = true
		}
		if hi < len(items)-1 && used+widths[hi+1]+2 <= width-14 {
			hi++
			used += widths[hi] + 2
			grew = true
		}
		if !grew {
			break
		}
	}
	line := r.sp(1)
	if lo > 0 {
		line += r.txt(t.muted, t.ch("‹", "<")+fmt.Sprintf("%d ", lo))
	}
	line += strings.Join(items[lo:hi+1], r.sp(2))
	if hi < len(items)-1 {
		line += r.txt(t.muted, fmt.Sprintf(" %d", len(items)-1-hi)+t.ch("›", ">"))
	}
	cnt := countsOf(c.snap)
	tail := r.txt(t.sub, fmt.Sprintf(" %d total", cnt.total))
	if cnt.bad > 0 {
		tail = r.bold(t.err, fmt.Sprintf(" %s%d", t.glyph(client.StateUnhealthy, 0), cnt.bad)) + tail
	}
	return r.lr(line, tail+r.sp(1), width)
}

func (c *cockpit) okLine(r rend) string {
	t := r.t
	switch {
	case !c.have:
		return ""
	case c.stale:
		return ""
	case len(c.snap.Services) > 0 && !c.snap.HasContainers():
		return r.sp(1) + r.txt(t.muted, "Nothing is running yet — press ") + r.bold(t.accent, "U") + r.txt(t.muted, " to start the project")
	}
	return r.sp(1) + r.txt(t.ok, t.ch("✔", "+")+" no problem") + r.txt(t.muted, " · ") + r.txt(t.sub, "services in alphabetical order; ") +
		r.bold(t.accent, "1-9") + r.txt(t.sub, " solo a service's logs, ") + r.bold(t.accent, "0") + r.txt(t.sub, " all")
}

func (c *cockpit) banner(m Model, r rend, width int, compact bool) string {
	t := r.t
	b := r.with(t.errBg)
	if t.NoColor {
		b = r
	}
	if c.stale {
		left := b.bold(t.err, "▌ "+t.ch("✗", "x")+" engine unreachable") + b.txt(t.fg, " — showing the last known state, retrying")
		if c.snapErr != "" && !compact {
			left += b.txt(t.muted, "  ·  "+c.snapErr)
		}
		return b.lr(left, b.txt(t.muted, "actions disabled "), width)
	}
	probs := problemsOf(c.snap)
	if len(probs) == 0 {
		return ""
	}
	p := probs[min(c.prob, len(probs)-1)]
	since0 := ""
	if a, ok := c.seen[p.service]; ok && !a.at.IsZero() {
		since0 = " for " + since(m.now.Sub(a.at))
	}
	verb := "is " + p.state.String()
	left := b.bold(t.err, "▌ "+t.glyph(p.state, 0)+" ") + b.bold(t.fg, p.service) + b.txt(t.fg, " "+verb+since0)
	if p.blocker != "" {
		left += b.txt(t.muted, "  ·  ") + b.txt(t.sub, "waits on ") + b.bold(t.fg, p.blocker) + b.txt(t.warn, " "+t.glyph(p.blockSt, 0)+" "+p.blockSt.String())
	}
	if compact {
		return b.lr(left, b.txt(t.muted, fmt.Sprintf("%d/%d ", c.prob+1, len(probs)))+b.bold(t.err, "!")+b.txt(t.sub, " why "), width)
	}
	right := b.txt(t.muted, fmt.Sprintf("problem %d of %d   ", c.prob+1, len(probs))) + b.bold(t.err, "!") + b.txt(t.sub, " diagnose   ") +
		b.bold(t.accent, "l") + b.txt(t.sub, " solo logs   ") + b.bold(t.accent, "r") + b.txt(t.sub, " restart  ")
	return b.lr(left, right, width)
}

// ───────────────────────────── logs ─────────────────────────────

func (c *cockpit) scopeLabel() string {
	if len(c.scope) == 0 {
		return "all services"
	}
	var names []string
	for _, s := range c.snap.Services {
		if c.scope[s.Name] {
			names = append(names, s.Name)
		}
	}
	return strings.Join(names, ", ")
}

func (c *cockpit) svcIndex(name string) int {
	for i, s := range c.snap.Services {
		if s.Name == name {
			return i
		}
	}
	return 0
}

func (c *cockpit) nameWidth() int {
	n := 4
	for _, s := range c.snap.Services {
		n = max(n, w(s.Name))
	}
	return min(n, 10)
}

func (c *cockpit) logLine(r rend, l logbuf.Line, width, nameW int, withTS bool) string {
	t := r.t
	if l.Note {
		txt := l.Text
		if l.Service != "" && !strings.HasPrefix(txt, l.Service) {
			txt = l.Service + " · " + txt
		}
		body := r.txt(t.sub, txt)
		left := r.txt(t.muted, repeat(t.ch("╌", "-"), 3)) + r.sp(1)
		fill := width - w(left) - w(body) - 2
		return r.pad(left+body+r.sp(1)+r.txt(t.muted, repeat(t.ch("╌", "-"), fill)), width)
	}
	col := t.svc[c.svcIndex(l.Service)%8]
	var sb strings.Builder
	if withTS {
		ts := "           "
		if !l.Time.IsZero() {
			ts = l.Time.Format("15:04:05.000")
		}
		sb.WriteString(r.txt(t.muted, ts) + r.sp(1))
	}
	name := l.Service
	if w(name) > nameW {
		name = name[:nameW-1] + t.ch("…", "~")
	}
	sb.WriteString(r.bold(col, padRight(name, nameW)) + r.txt(col, " "+t.ch("│", "|")+" "))
	lvl, rest := level(l.Text)
	if lvl != "" {
		sb.WriteString(r.level(lvl) + r.sp(1))
	}
	if l.Stderr && lvl == "" {
		sb.WriteString(r.txt(t.warn, rest))
	} else {
		sb.WriteString(r.txt(t.fg, rest))
	}
	return r.pad(sb.String(), width)
}

func (r rend) level(l string) string {
	switch strings.ToUpper(l) {
	case "ERROR", "ERR", "FATAL", "PANIC":
		return r.bold(r.t.err, l)
	case "WARN", "WARNING":
		return r.bold(r.t.warn, l)
	}
	return r.txt(r.t.muted, l)
}

// logRows returns the visible log rows for a pane of the given interior size.
func (c *cockpit) logRows(r rend, width, height int, timeOK bool) []string {
	lines, _ := c.buf.Window(c.filter(), height, c.skip)
	nameW := c.nameWidth()
	rows := make([]string, 0, height)
	for _, l := range lines {
		rows = append(rows, c.logLine(r, l, width, nameW, c.showTime && timeOK))
	}
	return rows
}

func (c *cockpit) logStatus(r rend) string {
	t := r.t
	total := c.buf.Count(c.filter())
	var s string
	if c.follow {
		s = r.txt(t.ok, t.ch("●", "*")) + r.txt(t.sub, " following")
	} else {
		s = r.bold(t.warn, t.ch("▲", "^")+" paused") + r.txt(t.sub, fmt.Sprintf(" · %d newer · ", c.skip)) + r.bold(t.accent, "G") + r.txt(t.sub, " resume")
	}
	if c.query.val != "" || c.query.on {
		s += r.txt(t.muted, " · ") + r.txt(t.fg, "/"+c.query.val) + r.txt(t.accent, r.t.ch("▏", "_")) + r.txt(t.muted, fmt.Sprintf(" %d matches", total))
	} else {
		s += r.txt(t.muted, fmt.Sprintf(" · %d lines", total))
	}
	return s
}

func (c *cockpit) logPanel(m Model, r rend, width, height int) string {
	t := r.t
	if c.have && len(c.snap.Services) > 0 && !c.snap.HasContainers() {
		return c.launchpad(r, width, height)
	}
	var body []string
	if c.buf.Len() == 0 {
		body = []string{"", r.sp(1) + r.txt(t.muted, "Waiting for the first log lines… "+t.glyph(client.StateBuilding, m.spin))}
	} else {
		body = c.logRows(r, width-4, height-2, width >= 110)
		if len(body) == 0 {
			body = []string{"", r.sp(1) + r.txt(t.muted, "No line matches the scope and search. ") + r.keycap("esc") + r.txt(t.muted, " clears them")}
		}
	}
	title := r.bold(t.fg, "logs") + r.txt(t.muted, " · ") + r.txt(t.sub, c.scopeLabel())
	return r.box(title, c.logStatus(r), body, width, height, t.border)
}

func (c *cockpit) logsCompact(m Model, r rend, width, height int) []string {
	t := r.t
	title := r.bold(t.fg, "logs") + r.txt(t.muted, " · ") + r.txt(t.sub, c.scopeLabel())
	out := []string{r.titledRule(title, c.logStatus(r), width)}
	if c.have && len(c.snap.Services) > 0 && !c.snap.HasContainers() {
		lp := c.launchpadLines(r, height)
		return append(out, lp...)
	}
	rows := c.logRows(r, width, height, false)
	if c.buf.Len() == 0 {
		rows = []string{r.sp(1) + r.txt(t.muted, "Waiting for the first log lines… "+t.glyph(client.StateBuilding, m.spin))}
	}
	for len(rows) < height {
		rows = append(rows, r.sp(width))
	}
	return append(out, rows...)
}

func (c *cockpit) launchpadLines(r rend, height int) []string {
	t := r.t
	lines := []string{"", r.sp(1) + r.bold(t.fg, c.ref.Name) + r.txt(t.sub, " is not running. Nothing was created yet.")}
	lines = append(lines, "")
	for i, svc := range c.snap.Services {
		if len(lines) >= height-5 {
			lines = append(lines, r.sp(3)+r.txt(t.muted, fmt.Sprintf("… and %d more", len(c.snap.Services)-i)))
			break
		}
		img := svc.Image
		if svc.Built {
			img = "built from source"
		}
		lines = append(lines, r.sp(3)+r.txt(t.muted, t.glyph(client.StateNotCreated, 0)+" ")+r.bold(t.svc[i%8], padRight(svc.Name, c.nameWidth()+2))+r.txt(t.muted, img))
	}
	lines = append(lines, "",
		r.sp(1)+r.keycap("U")+r.txt(t.sub, " up   ")+r.keycap("W")+r.txt(t.sub, " up + watch   ")+r.keycap("b")+r.txt(t.sub, " build   ")+r.keycap("?")+r.txt(t.sub, " help"),
		r.sp(1)+r.txt(t.faint, "$ ")+r.txt(t.muted, "docker compose up -d"))
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines[:height]
}

func (c *cockpit) launchpad(r rend, width, height int) string {
	return r.box(r.bold(r.t.fg, "launchpad"), r.txt(r.t.muted, "press U to start"), c.launchpadLines(r, height-2), width, height, r.t.accent)
}

// ───────────────────────────── activity ─────────────────────────────

func (c *cockpit) activityLine(m Model, r rend, a activity, width int, compact bool) string {
	t := r.t
	tcol := t.sub
	for i, s := range c.snap.Services {
		if s.Name == a.target {
			tcol = t.svc[i%8]
		}
	}
	ts := a.at.Format("15:04:05")
	if compact {
		ts = a.at.Format("15:04")
	}
	targetW := 13
	if compact {
		targetW = 8
	}
	left := r.txt(t.muted, ts) + r.sp(2) + r.txt(t.stateColor(a.state), t.glyph(a.state, m.spin)) + r.sp(1) + r.bold(t.fg, padRight(a.kind, 8)) + r.bold(tcol, padRight(a.target, targetW))
	mid := r.txt(t.sub, a.text)
	if a.running && a.pct >= 0 {
		bw, msgW := 26, 32
		if compact {
			bw, msgW = 12, 18
		}
		mid = r.pad(r.txt(t.sub, a.text), msgW) + r.sp(1) + r.progress(float64(a.pct)/100, bw) + r.txt(t.fg, fmt.Sprintf(" %d%%", a.pct))
	}
	dur := ""
	if a.running {
		dur = r.txt(t.muted, " "+since(m.now.Sub(a.at)))
	}
	cli := ""
	if !compact && a.cli != "" {
		if strings.HasPrefix(a.cli, "docker") {
			cli = r.txt(t.faint, "$ ") + r.txt(t.muted, a.cli)
		} else {
			cli = r.bold(t.accent, a.cli)
		}
	}
	return r.lr(left+mid+dur, cli, width)
}

func (c *cockpit) activityLines(m Model, r rend, width, n int, compact bool) []string {
	var out []string
	for i := 0; i < len(c.acts) && len(out) < n; i++ {
		out = append(out, c.activityLine(m, r, c.acts[i], width, compact))
	}
	if len(out) == 0 {
		msg := "No operation yet — U up · W watch · r restart · b rebuild. Each one shows its docker compose command here."
		if compact {
			msg = "No operation yet — U up · W watch · r restart · b rebuild"
		}
		out = append(out, r.sp(1)+r.txt(r.t.muted, msg))
	}
	for len(out) < n {
		out = append(out, "")
	}
	for i := range out {
		out[i] = r.pad(out[i], width)
	}
	return out
}

func (c *cockpit) activityPanel(m Model, r rend, width, height int) string {
	t := r.t
	body := c.activityLines(m, r, width-4, height-2, false)
	return r.box(r.bold(t.fg, "activity"), r.txt(t.muted, "ops and engine events · newest first"), body, width, height, t.border)
}

// ───────────────────────────── footer and status ─────────────────────────────

func (c *cockpit) hints() []keyHint {
	h := []keyHint{
		{"r", "restart", 1, 0},
		{"b", "rebuild", 3, 0},
		{"s", "stop", 4, 0},
		{"e", "shell", 5, 0},
		{"o", "open", 6, 0},
		{"!", "why", 1, 1},
		{"enter", "details", 4, 1},
		{"1-9", "solo", 2, 1},
		{"@", "scope", 6, 1},
		{"W", "watch", 2, 2},
		{"U", "up", 2, 2},
		{"D", "down", 2, 2},
		{"/", "search", 5, 3},
		{"P", "projects", 3, 3},
		{"?", "help", 0, 4},
		{"q", "quit", 0, 4},
	}
	if !c.follow {
		h = append(h, keyHint{"G", "resume", 1, 3})
	}
	return h
}

func (c *cockpit) statusLine(m Model, r rend, width int) string {
	t := r.t
	if m.note.text != "" {
		col := t.sub
		if m.note.bad {
			col = t.err
		}
		return r.pad(r.sp(1)+r.bold(col, m.note.text), width)
	}
	follow := r.pill("FOLLOW", t.ch("●", "*"), t.okBg, t.ok)
	if !c.follow {
		follow = r.pill("FOLLOW", "off", t.warnBg, t.warn)
	}
	scope := "all"
	if n := len(c.scope); n > 0 {
		scope = fmt.Sprintf("%d of %d", n, len(c.snap.Services))
	}
	focus := "-"
	if c.have && c.focus < len(c.snap.Services) {
		focus = c.snap.Services[c.focus].Name
	}
	watch := r.pill("WATCH", "off", t.keyBg, t.sub)
	if c.watchOn {
		watch = r.pill("WATCH", "on", t.accent, t.onAcc)
	}
	ops := m.runningOps()
	left := follow + r.sp(1) + r.pill("SCOPE", scope, t.keyBg, t.fg) + r.sp(1) + r.pill("FOCUS", focus, t.focusBg, t.accent) + r.sp(1) + watch
	if ops > 0 {
		left += r.sp(1) + r.pill("OPS", itoa(ops), t.warnBg, t.warn)
	}
	if m.opts.ReadOnly {
		left += r.sp(1) + r.pill("MODE", "READ-ONLY", t.errBg, t.err)
	}
	right := ""
	if width >= 120 && c.have {
		cnt := countsOf(c.snap)
		right = r.txt(t.sub, fmt.Sprintf("%d services · %d containers", cnt.total, containerCount(c.snap)))
		if cnt.bad > 0 {
			right += r.txt(t.muted, " · ") + r.txt(t.err, fmt.Sprintf("%d with a problem", cnt.bad))
		}
		right += r.sp(1)
	}
	return r.lr(r.sp(1)+left, right, width)
}

var _ = time.Second
