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
	"image/color"
	"path/filepath"
	"slices"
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
	compact := lay == layCompact
	var notices []string
	if lb := c.loadBanner(r, width); lb != "" {
		notices = append(notices, lb)
	}
	if b := c.banner(m, r, width, compact); b != "" {
		notices = append(notices, b)
	}
	if cb := c.changedBanner(r, width); cb != "" && (!compact || len(notices) == 0) {
		notices = append(notices, cb)
	}
	if n := c.stoppedNotice(r); n != "" && (!compact || len(notices) == 0) {
		notices = append(notices, r.pad(n, width))
	}
	if n := c.orphanNotice(r); n != "" && !compact {
		notices = append(notices, r.pad(n, width))
	}
	switch {
	case len(notices) > 0:
		top = append(top, notices...)
		if !compact {
			top = append(top, r.sp(width))
		}
	case !compact:
		top = append(top, r.pad(c.okLine(r), width), r.sp(width))
	}
	topH := 0
	for _, s := range top {
		topH += lipgloss.Height(s)
	}
	foot := []string{r.footer(c.hints(m.detailsInline()), width), c.statusLine(m, r, width)}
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
	left := logo + r.sp(1) + r.bold(t.fg, c.ref.Name) + m.settingsPills(r)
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
		right := eng + r.sp(1) + r.txt(t.sub, m.now.Format("15:04")+" ")
		if with := m.composeTag(r, false) + right; w(left)+w(with)+2 <= width { // the version only when there is room
			right = with
		}
		return r.lr(left, right, width)
	}
	sep := r.txt(t.faint, "  "+t.ch("│", "|")+"  ")
	ctxPart := ""
	if ctx := m.env.Context; ctx != "" {
		ctxPart = r.txt(t.muted, "context ") + r.txt(t.sub, ctx) + sep
	}
	eng := r.bold(t.err, t.ch("✗", "x")+" engine unreachable")
	if m.engineOK {
		eng = r.txt(t.ok, t.ch("●", "*")) + r.txt(t.muted, " engine ")
		if m.env.ServerVersion != "" {
			eng += r.txt(t.sub, m.env.ServerVersion)
		}
	}
	clock := sep + r.txt(t.sub, m.now.Format("15:04:05")+" ")
	// the version goes first when the line is full: never the logo, the engine or the clock
	right := ctxPart + m.composeTag(r, true) + eng + clock
	if w(left)+w(right)+2 > width {
		right = ctxPart + eng + clock
	}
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
	if b, ok := c.building[svc.Name]; ok {
		return fmt.Sprintf("building %d/%d", b[0], b[1])
	}
	if svc.Job {
		return c.jobDetail(m, svc)
	}
	if svc.Disabled {
		return "profile " + strings.Join(svc.Profiles, ",")
	}
	if svc.Orphan {
		return "orphan " + st.String()
	}
	since0 := func() string {
		if a, ok := c.seen[svc.Name]; ok && !a.at.IsZero() {
			return " " + since(m.now.Sub(a.at))
		}
		return ""
	}
	switch st {
	case client.StateDone:
		return "done · exit 0"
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

// jobDetail is the chip text of a declared job.
func (c *cockpit) jobDetail(m Model, svc client.Service) string {
	switch run := svc.JobRun; {
	case run == nil:
		return "job · " + svc.Schedule
	case run.Running:
		return "job running " + since(m.now.Sub(run.Started))
	case run.ExitCode == 0:
		return "job done · " + since(run.Ended.Sub(run.Started))
	default:
		return fmt.Sprintf("job exit %d · %s", run.ExitCode, since(run.Ended.Sub(run.Started)))
	}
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
	cr := r.rowRend(i == c.focus)
	switch {
	case i == c.focus:
		bc = t.accent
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
	if _, ok := c.building[svc.Name]; ok {
		st = client.StateBuilding
	}
	mark := ""
	if len(c.scope) > 0 && c.scope[svc.Name] {
		mark = cr.bold(t.accent, t.ch("◉", "x"))
	}
	right := mark
	if s, ok := c.usage(m, svc.Name); ok && st != client.StateBuilding {
		if mt := metrics(s, inner-w(name)-2-w(mark)); mt != "" {
			right = cr.txt(t.muted, mt)
			if mark != "" {
				right += cr.sp(1) + mark
			}
		}
	}
	l1 := cr.lr(name, right, inner)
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
	if lay != layCompact && (width-(n-1))/n >= 17 {
		gap := 1
		cw := (width - gap*(n-1)) / n
		extra := width - (cw*n + gap*(n-1))
		var chips []string
		for i := range c.snap.Services {
			ww := cw
			if i < extra {
				ww++
			}
			chips = append(chips, r.hitLines(hitAct{kind: hitFocus, n: i}, c.chip(m, r, i, ww)))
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
		cr := r.rowRend(i == c.focus)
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
		items[i], widths[i] = r.hit(hitAct{kind: hitFocus, n: i}, it), w(it)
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

// stoppedNames lists the services whose containers all exited cleanly or were stopped.
func (c *cockpit) stoppedNames() []string {
	var out []string
	for _, s := range c.snap.Services {
		if s.State() == client.StateExited && !s.OneShot {
			out = append(out, s.Name)
		}
	}
	return out
}

// orphanNotice names the containers that no longer belong to a service of the file.
func (c *cockpit) orphanNotice(r rend) string {
	t := r.t
	var names []string
	for _, s := range c.snap.Services {
		if s.Orphan {
			names = append(names, s.Name)
		}
	}
	if len(names) == 0 || !c.have {
		return ""
	}
	return r.sp(1) + r.txt(t.muted, t.ch("◇", "o")+" ") + r.bold(t.sub, strings.Join(names, ", ")) +
		r.txt(t.muted, " no longer in the compose file (orphans)  ·  ") + r.bold(t.accent, "D") + r.txt(t.sub, " down removes them")
}

func (c *cockpit) anyRunning() bool {
	for _, s := range c.snap.Services {
		for _, ct := range s.Containers {
			switch ct.State {
			case client.StateRunning, client.StateHealthy, client.StateStarting, client.StateUnhealthy, client.StateRestarting, client.StatePaused:
				return true
			}
		}
	}
	return false
}

// stoppedNotice tells, with the next keys, that part or all of the project is stopped.
func (c *cockpit) stoppedNotice(r rend) string {
	t := r.t
	stopped := c.stoppedNames()
	if !c.have || len(stopped) == 0 || c.stale {
		return ""
	}
	icon := r.txt(t.muted, t.glyph(client.StateExited, 0))
	var msg string
	if !c.anyRunning() && c.snap.HasContainers() {
		msg = r.bold(t.sub, "the stack is stopped") + r.txt(t.muted, " — containers still exist  ·  ") +
			r.bold(t.accent, "S") + r.txt(t.sub, " start  ") + r.bold(t.accent, "U") + r.txt(t.sub, " up  ") + r.bold(t.accent, "D") + r.txt(t.sub, " down")
	} else {
		names := strings.Join(stopped, ", ")
		if len(stopped) > 3 {
			names = fmt.Sprintf("%s and %d more", strings.Join(stopped[:3], ", "), len(stopped)-3)
		}
		msg = r.bold(t.sub, names+" stopped") + r.txt(t.muted, "  ·  ") + r.bold(t.accent, "S") + r.txt(t.sub, " start them")
	}
	return r.sp(1) + icon + r.sp(1) + msg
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

// loadProblem is why the compose file cannot be used, when it cannot.
func (c *cockpit) loadProblem() string {
	if c.snap.LoadErr != "" {
		return c.snap.LoadErr
	}
	return c.ref.Problem
}

// configChanged reports a compose file edited after the containers were created
// (and after the last `up` run here): gap G19, there is no public config-hash
// comparison, so the file's modification time stands in for it.
func (c *cockpit) configChanged() bool {
	if !c.have || c.snap.ConfigModTime.IsZero() || !c.snap.HasContainers() {
		return false
	}
	newest := c.appliedAt
	for _, s := range c.snap.Services {
		for _, ct := range s.Containers {
			if ct.Created.After(newest) {
				newest = ct.Created
			}
		}
	}
	return c.snap.ConfigModTime.After(newest.Add(2 * time.Second)) // container times have a one-second resolution
}

func (c *cockpit) changedBanner(r rend, width int) string {
	t := r.t
	if !c.configChanged() {
		return ""
	}
	b := r.with(t.warnBg)
	if t.NoColor {
		b = r
	}
	file := "the compose file"
	if len(c.ref.ConfigFiles) > 0 {
		file = filepath.Base(c.ref.ConfigFiles[0])
	}
	left := b.bold(t.warn, "▌ "+t.ch("↻", "@")+" "+file+" changed") + b.txt(t.fg, " since the containers were created")
	right := b.bold(t.accent, "U") + b.txt(t.sub, " applies it (only what diverged is recreated) ")
	return b.lr(left, right, width)
}

func (c *cockpit) loadBanner(r rend, width int) string {
	t := r.t
	why := c.loadProblem()
	if why == "" {
		return ""
	}
	b := r.with(t.warnBg)
	if t.NoColor {
		b = r
	}
	mode := "label-only mode: logs, stop, restart and down still work"
	if c.snap.Loaded {
		mode = "keeping the last good version"
	}
	left := b.bold(t.warn, "▌ "+t.ch("⚠", "!")+" compose file invalid") + b.txt(t.muted, " — "+mode+"  ·  ") + b.txt(t.fg, firstLine(why))
	return b.lr(left, b.txt(t.muted, "fix the file, it is re-read "), width)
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
	if p.state == client.StateFailed {
		verb = "has failed"
	}
	left := b.bold(t.err, "▌ "+t.glyph(p.state, 0)+" ") + b.bold(t.fg, p.service) + b.txt(t.fg, " "+verb+since0)
	if p.blocker != "" {
		left += b.txt(t.muted, "  ·  ") + b.txt(t.sub, "waits on ") + b.bold(t.fg, p.blocker) + b.txt(t.warn, " "+t.glyph(p.blockSt, 0)+" "+p.blockSt.String())
	}
	left = b.hitKey("!", left) // the whole message opens the diagnosis
	if compact {
		return b.lr(left, b.txt(t.muted, fmt.Sprintf("%d/%d ", c.prob+1, len(probs)))+b.hitKey("!", b.bold(t.err, "!")+b.txt(t.sub, " why ")), width)
	}
	right := b.txt(t.muted, fmt.Sprintf("problem %d of %d   ", c.prob+1, len(probs))) + b.hitKey("!", b.bold(t.err, "!")+b.txt(t.sub, " diagnose")) + b.sp(3) +
		b.hitKey("l", b.bold(t.accent, "l")+b.txt(t.sub, " solo logs")) + b.sp(3) + b.hitKey("r", b.bold(t.accent, "r")+b.txt(t.sub, " restart")) + b.sp(2)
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
	pf := c.logPrefix(r, l, nameW, withTS)
	lvl, rest := level(l.Text)
	var sb strings.Builder
	sb.WriteString(pf)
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

// logPrefix is the time, the service name and the bar before a line's text.
func (c *cockpit) logPrefix(r rend, l logbuf.Line, nameW int, withTS bool) string {
	t := r.t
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
	return sb.String()
}

// logRowsOf is the row(s) of one line: with wrap on, a long line continues on
// the rows below, indented under its text, so that nothing is cut.
func (c *cockpit) logRowsOf(r rend, l logbuf.Line, width, nameW int, withTS bool) []string {
	if !c.wrap || l.Note {
		return []string{c.logLine(r, l, width, nameW, withTS)}
	}
	t := r.t
	pf := c.logPrefix(r, l, nameW, withTS)
	lvl, rest := level(l.Text)
	head := ""
	if lvl != "" {
		head = lvl + " "
	}
	room := max(width-w(pf), 10)
	text := ansi.Wrap(head+rest, room, "")
	var rows []string
	for i, part := range strings.Split(text, "\n") {
		lead := pf
		if i > 0 {
			lead = r.sp(w(pf)-2) + r.txt(t.muted, t.ch("↳", ">")) + r.sp(1)
		}
		col := t.fg
		if l.Stderr && lvl == "" {
			col = t.warn
		}
		body := r.txt(col, part)
		if i == 0 && lvl != "" && strings.HasPrefix(part, lvl) {
			body = r.level(lvl) + r.txt(col, strings.TrimPrefix(part, lvl))
		}
		rows = append(rows, r.pad(lead+body, width))
	}
	return rows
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
		rows = append(rows, c.logRowsOf(r, l, width, nameW, c.showTime && timeOK)...)
	}
	if len(rows) > height { // wrapped lines take several rows: the newest stay
		rows = rows[len(rows)-height:]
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

// paneBorder is the border of a pane: the accent colour marks the pane the keys act on.
func (c *cockpit) paneBorder(t Theme, p paneID) color.Color {
	switch {
	case c.pane != p:
		return t.border
	case t.NoColor:
		return t.fg
	}
	return t.accent
}

func (c *cockpit) logPanel(m Model, r rend, width, height int) string {
	t := r.t
	if c.have && len(c.snap.Services) > 0 && !c.snap.HasContainers() {
		return c.launchpad(r, width, height)
	}
	var body []string
	if c.have && len(c.snap.Services) == 0 {
		return r.box(r.bold(t.fg, "nothing to show"), "", c.emptyProject(r, width-4), width, height, t.border)
	}
	if c.buf.Len() == 0 {
		body = []string{"", r.sp(1) + r.txt(t.muted, "Waiting for the first log lines… "+t.glyph(client.StateBuilding, m.spin))}
	} else {
		body = c.logRows(r, width-4, height-2, width >= 110)
		if len(body) == 0 {
			body = []string{"", r.sp(1) + r.txt(t.muted, "No line matches the scope and search. ") + r.keycap("esc") + r.txt(t.muted, " clears them")}
		}
	}
	title := r.bold(t.fg, "logs") + r.txt(t.muted, " · ") + r.txt(t.sub, c.scopeLabel())
	return r.box(title, c.logStatus(r), body, width, height, c.paneBorder(t, paneLogs))
}

// emptyProject explains a project with neither containers nor a usable file.
func (c *cockpit) emptyProject(r rend, width int) []string {
	t := r.t
	out := []string{""}
	if why := c.loadProblem(); why != "" {
		out = append(out, r.sp(1)+r.bold(t.warn, "The compose file cannot be loaded, and no container of this project exists."))
		for _, l := range wrapText(firstLine(why), max(width-4, 20)) {
			out = append(out, r.sp(3)+r.txt(t.err, l))
		}
		return append(out, "", r.sp(1)+r.txt(t.sub, "Fix the file: it is read again every few seconds. "), r.sp(1)+r.keycap("P")+r.txt(t.sub, " back to the project list"))
	}
	return append(out, r.sp(1)+r.txt(t.sub, "This project has no service and no container."), "", r.sp(1)+r.keycap("P")+r.txt(t.sub, " back to the project list"))
}

func (c *cockpit) logsCompact(m Model, r rend, width, height int) []string {
	t := r.t
	title := r.bold(t.fg, "logs") + r.txt(t.muted, " · ") + r.txt(t.sub, c.scopeLabel())
	out := []string{r.titledRule(title, c.logStatus(r), width)}
	if c.have && len(c.snap.Services) > 0 && !c.snap.HasContainers() {
		lp := c.launchpadLines(r, height)
		return append(out, lp...)
	}
	if c.have && len(c.snap.Services) == 0 {
		rows := c.emptyProject(r, width)
		for len(rows) < height {
			rows = append(rows, "")
		}
		return append(out, rows[:height]...)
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
	notes := c.buf.Recent("", max(min(height-11, 16), 6))
	reserve := 5
	if len(notes) > 0 {
		reserve += len(notes) + 1
	}
	for i, svc := range c.snap.Services {
		if len(lines) >= height-reserve {
			lines = append(lines, r.sp(3)+r.txt(t.muted, fmt.Sprintf("… and %d more", len(c.snap.Services)-i)))
			break
		}
		img := svc.Image
		if svc.Built {
			img = "built from source"
		}
		if svc.Disabled {
			img = "off: profile " + strings.Join(svc.Profiles, ",")
		}
		lines = append(lines, r.sp(3)+r.txt(t.muted, t.glyph(client.StateNotCreated, 0)+" ")+r.bold(t.svc[i%8], padRight(svc.Name, c.nameWidth()+2))+r.txt(t.muted, img))
	}
	if len(notes) > 0 {
		lines = append(lines, "")
		for _, n := range notes {
			lines = append(lines, r.sp(1)+r.txt(t.err, n.Text))
		}
	}
	lines = append(lines, "",
		r.footerKeys([][2]string{{"U", "up… (all, or pick services · build · pull)"}, {"b", "build…"}, {"W", "up + watch"}, {"?", "help"}}),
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
	left := r.txt(t.muted, ts) + r.sp(2) + r.txt(t.stateColor(a.state), t.glyph(a.state, m.spin)) + r.sp(1) + r.bold(t.fg, padRight(a.kind, 8)) + r.bold(tcol, r.pad(a.target, targetW-1)) + r.sp(1)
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
		msg := "No operation yet — U up… · W watch · r restart · b build. Each one shows its docker compose command here."
		if compact {
			msg = "No operation yet — U up… · W watch · r restart · b build"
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

func (c *cockpit) hints(detailsInline bool) []keyHint {
	restart := "restart"
	if c.have && c.focus < len(c.snap.Services) && c.snap.Services[c.focus].Job {
		restart = "run job"
	}
	h := []keyHint{
		{"r", restart, 1, 0},
		{"b", "build", 3, 0},
		{"s", "stop", 4, 0},
		{"e", "shell", 5, 0},
		{"o", "open", 6, 0},
		{"!", "why", 1, 1},
		{"1-9", "solo", 2, 1},
		{"@", "scope", 6, 1},
		{"W", "watch", 2, 2},
		{"U", "up…", 2, 2},
		{"D", "down", 2, 2},
		{"/", "search", 5, 3},
		{"w", "wrap", 6, 3},
		{"ctrl+p", "palette", 3, 4},
		{"P", "projects", 3, 3},
		{"?", "help", 0, 4},
		{"q", "quit", 0, 4},
	}
	if !detailsInline { // the details are already on screen: enter would show them twice
		i := slices.IndexFunc(h, func(k keyHint) bool { return k.key == "!" })
		h = slices.Insert(h, i+1, keyHint{"enter", "details", 4, 1})
	}
	if !c.follow {
		h = append(h, keyHint{"G", "resume", 1, 3})
	}
	if len(c.stoppedNames()) > 0 {
		h = append(h, keyHint{"S", "start", 1, 0})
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
	if c.wrap {
		left += r.sp(1) + r.pill("WRAP", "on", t.accent, t.onAcc)
	}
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
		if c.snap.OneOffs > 0 {
			right += r.txt(t.muted, fmt.Sprintf(" · %d one-off", c.snap.OneOffs))
		}
		if cnt.bad > 0 {
			right += r.txt(t.muted, " · ") + r.txt(t.err, fmt.Sprintf("%d with a problem", cnt.bad))
		}
		right += r.sp(1)
	}
	return r.lr(r.sp(1)+left, right, width)
}
