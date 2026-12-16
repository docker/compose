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
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

func (r rend) section(title, meta string, width int) string {
	return r.lr(r.bold(r.t.fg, title), r.txt(r.t.muted, meta), width)
}

// serviceBody renders the facts about one service: the diagnosis when it has
// a problem, the summary otherwise. It is shared by the focus card, the card
// overlay and the diagnosis overlay.
func (c *cockpit) serviceBody(m Model, r rend, name string, width int, compact bool) []string {
	t := r.t
	svc, ok := c.snap.Service(name)
	if !ok {
		return []string{"", r.sp(1) + r.txt(t.muted, "service not found")}
	}
	ie, haveInsp := c.insp[name]
	b := []string{c.stateLine(m, r, svc, ie, haveInsp)}
	if !compact {
		b = append(b, "")
	}
	if svc.Job {
		return append(b, c.jobLines(m, r, svc, width)...)
	}
	b = append(b, c.causeLines(r, name, width)...)
	b = append(b, c.healthLines(m, r, svc, ie, haveInsp, width, compact)...)
	b = append(b, "")
	b = append(b, c.dependLines(m, r, svc, width)...)
	b = append(b, c.errorLines(r, name, width, compact)...)
	if !compact {
		b = append(b, "")
		b = append(b, infoLines(r, svc)...)
		b = append(b, c.usageLines(m, r, name, width)...)
	}
	return b
}

// jobLines is the card of a declared job: how it is triggered and how its last run went.
func (c *cockpit) jobLines(m Model, r rend, svc client.Service, width int) []string {
	t := r.t
	b := []string{r.section("Job", svc.Schedule, width)}
	if svc.Image != "" {
		b = append(b, r.sp(1)+r.txt(t.muted, "image   ")+r.txt(t.fg, svc.Image))
	}
	b = append(b, "", r.section("Last run from this TUI", "", width))
	switch run := svc.JobRun; {
	case run == nil:
		b = append(b, r.sp(1)+r.txt(t.muted, "never run here: Compose keeps no history of job runs (gap G20)"))
	case run.Running:
		b = append(b, r.sp(1)+r.txt(t.warn, "running for "+since(m.now.Sub(run.Started))))
	default:
		col := t.ok
		if run.ExitCode != 0 {
			col = t.err
		}
		b = append(b, r.sp(1)+r.bold(col, fmt.Sprintf("exit %d", run.ExitCode))+r.txt(t.sub, " after "+since(run.Ended.Sub(run.Started))))
	}
	errs := recentErrors(c.buf, svc.Name, 3)
	if len(errs) > 0 {
		b = append(b, "", r.section("Output with errors", "heuristic", width))
		for _, e := range errs {
			b = append(b, r.sp(1)+r.txt(t.fg, e.Line.Text))
		}
	}
	return append(b, "", r.footerKeys([][2]string{{"r", "run again"}, {"l", "solo its output"}}))
}

func (c *cockpit) stateLine(m Model, r rend, svc client.Service, ie inspEntry, haveInsp bool) string {
	t := r.t
	st := svc.State()
	label := " " + t.glyph(st, m.spin) + " " + upper(st.String()) + " "
	badge := lipgloss.NewStyle().Foreground(t.stateColor(st)).Bold(true).Render(label)
	if !t.NoColor {
		bg := t.okBg
		switch {
		case st.Faulty():
			bg = t.errBg
		case st == client.StateStarting:
			bg = t.warnBg
		case st != client.StateHealthy && st != client.StateRunning:
			bg = t.keyBg
		}
		badge = lipgloss.NewStyle().Background(bg).Foreground(t.stateColor(st)).Bold(true).Render(label)
	}
	line := badge
	if a, ok := c.seen[svc.Name]; ok && !a.at.IsZero() {
		line += r.txt(t.sub, "  for "+since(m.now.Sub(a.at)))
	}
	if haveInsp && ie.err == "" {
		line += r.txt(t.muted, fmt.Sprintf("  ·  restarts %d", ie.in.Restarts))
		if ie.in.OOMKilled {
			line += r.txt(t.muted, "  ·  ") + r.bold(t.err, "OOM killed")
		}
	}
	return line
}

func (c *cockpit) causeLines(r rend, name string, width int) []string {
	t := r.t
	var b []string
	for _, p := range problemsOf(c.snap) {
		if p.service == name && p.blocker != "" {
			b = append(b, r.section("Probable cause", "inferred", width),
				r.sp(1)+r.bold(c.svcColor(t, name), name)+r.txt(t.fg, " needs ")+r.bold(c.svcColor(t, p.blocker), p.blocker)+r.txt(t.fg, " (depends_on: service_healthy)"),
				r.sp(1)+r.bold(c.svcColor(t, p.blocker), p.blocker)+r.txt(t.fg, " is still ")+r.txt(t.warn, t.glyph(p.blockSt, 0)+" "+p.blockSt.String()), "")
		}
	}
	return b
}

func (c *cockpit) healthLines(m Model, r rend, svc client.Service, ie inspEntry, haveInsp bool, width int, compact bool) []string {
	limit := 4
	if compact {
		limit = 3
	}
	return c.healthLinesN(m, r, svc, ie, haveInsp, width, limit)
}

func (c *cockpit) healthLinesN(m Model, r rend, svc client.Service, ie inspEntry, haveInsp bool, width, limit int) []string {
	t := r.t
	switch {
	case svc.Healthcheck == "" && (!haveInsp || ie.in.Probe.Test == ""):
		return []string{r.section("Healthcheck", "none defined", width)}
	case haveInsp && ie.err != "":
		return []string{r.section("Healthcheck", "", width), r.sp(1) + r.txt(t.muted, "engine: "+ie.err)}
	case !haveInsp:
		return []string{
			r.section("Healthcheck", "", width), r.sp(1) + r.txt(t.muted, "$ ") + r.txt(t.fg, svc.Healthcheck),
			r.sp(1) + r.txt(t.muted, "reading the probe log… "+t.glyph(client.StateBuilding, m.spin)),
		}
	}
	meta := ""
	if p := ie.in.Probe; p.Interval > 0 {
		meta = fmt.Sprintf("every %s · timeout %s · retries %d", p.Interval, p.Timeout, p.Retries)
	}
	test := ie.in.Probe.Test
	if test == "" {
		test = svc.Healthcheck
	}
	b := []string{r.section("Healthcheck", meta, width), r.sp(1) + r.txt(t.sub, "$ ") + r.txt(t.fg, test)}
	for i, pr := range ie.in.Probes {
		if i >= limit {
			break
		}
		g, col := t.ch("✔", "+"), t.ok
		if pr.ExitCode != 0 {
			g, col = t.ch("✗", "x"), t.err
		}
		out := pr.Output
		if out == "" {
			out = fmt.Sprintf("exit %d", pr.ExitCode)
		}
		left := r.sp(1) + r.txt(t.muted, pr.Start.Format("15:04:05")) + r.sp(2) + r.txt(col, g) + r.sp(2) + r.txt(t.fg, firstLine(out))
		b = append(b, r.lr(left, r.txt(t.muted, pr.Duration.Round(time.Millisecond).String()), width))
	}
	return b
}

func (c *cockpit) dependLines(m Model, r rend, svc client.Service, width int) []string {
	t := r.t
	if len(svc.DependsOn) == 0 {
		return nil
	}
	b := []string{r.section("Depends on", "condition", width)}
	for i, d := range svc.DependsOn {
		branch := t.ch("├─ ", "|- ")
		if i == len(svc.DependsOn)-1 {
			branch = t.ch("└─ ", "`- ")
		}
		dep, _ := c.snap.Service(d.Service)
		dst := dep.State()
		right := ""
		if d.Condition == "service_healthy" && dst != client.StateHealthy {
			right = r.bold(t.warn, t.ch("◀", "<")+" blocking")
		}
		left := r.sp(1) + r.txt(t.muted, branch) + r.bold(c.svcColor(t, d.Service), padRight(d.Service, 8)) +
			r.txt(t.stateColor(dst), padRight(t.glyph(dst, m.spin)+" "+dst.String(), 14)) + r.txt(t.muted, d.Condition)
		b = append(b, r.lr(left, right, width))
	}
	return append(b, "")
}

func (c *cockpit) errorLines(r rend, name string, width int, compact bool) []string {
	t := r.t
	limit := 3
	if compact {
		limit = 2
	}
	b := []string{r.section("Recent errors", "heuristic · last 200 lines", width)}
	errs := recentErrors(c.buf, name, limit)
	if len(errs) == 0 {
		b = append(b, r.sp(1)+r.txt(t.muted, "none in the buffered lines"))
	}
	for _, e := range errs {
		lvl, rest := level(e.Line.Text)
		if lvl == "" {
			lvl = "ERROR"
		}
		cnt := ""
		if e.Count > 1 {
			cnt = r.txt(t.muted, fmt.Sprintf("×%d", e.Count))
		}
		b = append(b, r.lr(r.sp(1)+r.level(lvl)+r.sp(2)+r.txt(t.fg, rest), cnt, width))
	}
	return b
}

func infoLines(r rend, svc client.Service) []string {
	t := r.t
	var b []string
	if ports := svc.Ports(); len(ports) > 0 {
		ps := make([]string, 0, len(ports))
		for _, p := range ports {
			ps = append(ps, fmt.Sprintf("%d→%d", p.Public, p.Target))
		}
		b = append(b, r.sp(1)+r.txt(t.muted, "ports   ")+r.txt(t.fg, strings.Join(ps, ", ")))
	}
	if svc.Image != "" {
		b = append(b, r.sp(1)+r.txt(t.muted, "image   ")+r.txt(t.fg, svc.Image))
	}
	for i, wr := range svc.Watch {
		lbl := "        "
		if i == 0 {
			lbl = "watch   "
		}
		b = append(b, r.sp(1)+r.txt(t.muted, lbl)+r.txt(t.fg, wr.Action+" "+wr.Path))
	}
	return b
}

func upper(s string) string {
	b := []byte(s)
	for i, ch := range b {
		if ch >= 'a' && ch <= 'z' {
			b[i] = ch - 32
		}
	}
	return string(b)
}

func (c *cockpit) svcColor(t Theme, name string) color.Color {
	return t.svc[c.svcIndex(name)%8]
}

func (c *cockpit) focusCard(m Model, r rend, width, height int) string {
	t := r.t
	if !c.have || len(c.snap.Services) == 0 {
		return r.box(r.bold(t.fg, "focus"), "", []string{"", r.sp(1) + r.txt(t.muted, "no service yet")}, width, height, t.border)
	}
	svc := c.snap.Services[c.focus]
	st := svc.State()
	title := r.txt(t.stateColor(st), t.glyph(st, m.spin)) + r.sp(1) + r.bold(c.svcColor(t, svc.Name), svc.Name) + r.txt(t.muted, " · focus")
	body := c.serviceTab(m, r, svc.Name, width-4, height-2, [][2]string{{"!", "diagnose"}, {"l", "solo logs"}, {"r", "restart"}, {"e", "shell"}, {"]", "next tab"}})
	bc := t.accent
	if t.NoColor {
		bc = t.fg
	}
	return r.box(title, r.txt(t.muted, "enter ⤢"), body, width, height, bc)
}

func (r rend) footerKeys(items [][2]string) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, r.hitKey(it[0], r.bold(r.t.accent, it[0])+r.txt(r.t.sub, " "+it[1])))
	}
	return r.sp(1) + strings.Join(parts, r.sp(2))
}

func (m Model) viewDiag(r rend) string {
	t := r.t
	p := r.with(t.panel)
	c := m.ck
	width, height := min(m.width-6, 78), min(m.height-2, 30)
	body := c.serviceBody(m, p, m.ov.service, width-4, height < 30)
	body = append(body, "", p.footerKeys([][2]string{{"l", "api logs"}, {"r", "restart"}, {"b", "rebuild"}, {"e", "shell"}, {"!", "next problem"}, {"esc", "close"}}))
	probs := problemsOf(c.snap)
	title := p.txt(t.err, t.glyph(client.StateUnhealthy, 0)) + p.sp(1) + p.bold(t.fg, "Why is "+m.ov.service+" "+stateWord(c, m.ov.service)+"?")
	return p.box(title, p.txt(t.muted, fmt.Sprintf("%d/%d problems", min(c.prob+1, len(probs)), len(probs))), body, width, min(height, len(body)+2), t.accent)
}

func stateWord(c *cockpit, name string) string {
	if s, ok := c.snap.Service(name); ok {
		return s.State().String()
	}
	return "failing"
}

func (m Model) viewCardOverlay(r rend) string {
	t := r.t
	p := r.with(t.panel)
	c := m.ck
	width, height := min(m.width-6, 84), min(m.height-2, 32)
	body := c.serviceTab(m, p, m.ov.service, width-4, height-2, [][2]string{{"]", "next tab"}, {"r", "restart"}, {"b", "build"}, {"e", "shell"}, {"l", "solo logs"}, {"esc", "close"}})
	return p.box(p.bold(c.svcColor(t, m.ov.service), m.ov.service)+p.txt(t.muted, " · details"), p.txt(t.muted, "esc closes"), body, width, min(height, len(body)+2), t.accent)
}
