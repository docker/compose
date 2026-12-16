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
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// The focus card and the details overlay have tabs: the diagnosis first
// (what is wrong), then the other facts about the service.

var tabNames = []string{"Diagnosis", "Logs", "Health", "Stats", "Config", "Inspect"}

func (r rend) tabStrip(active int, width int) string {
	t := r.t
	var parts []string
	for i, n := range tabNames {
		act := hitAct{kind: hitTab, n: i}
		switch {
		case i != active:
			parts = append(parts, r.hit(act, r.txt(t.muted, " "+n+" ")))
		case t.NoColor:
			parts = append(parts, r.hit(act, lipgloss.NewStyle().Reverse(true).Bold(true).Render(" "+n+" ")))
		default:
			parts = append(parts, r.hit(act, lipgloss.NewStyle().Background(t.accent).Foreground(t.bg).Bold(true).Render(" "+n+" ")))
		}
	}
	return r.pad(r.sp(1)+strings.Join(parts, r.txt(t.faint, t.ch("│", "|"))), width)
}

func (m Model) cycleTab(d int) (Model, tea.Cmd) {
	c := m.ck.clone()
	c.tab = (c.tab + d + len(tabNames)) % len(tabNames)
	m.ck = c
	return m.askInspect() // the Health and Inspect tabs show what the engine says
}

// serviceTab renders the active tab of a service into at most height rows
// (footer included): the card never ends in a large empty area.
func (c *cockpit) serviceTab(m Model, r rend, name string, width, height int, footer [][2]string) []string {
	var body []string
	switch c.tab {
	case 1:
		body = c.logsTab(m, r, name, width, height-5)
	case 2:
		body = c.healthTab(m, r, name, width)
	case 3:
		body = c.statsTab(m, r, name, width)
	case 4:
		body = c.configTab(r, name, width)
	case 5:
		body = c.inspectTab(m, r, name, width)
	default:
		body = c.serviceBody(m, r, name, width, height < 24)
		if free := height - len(body) - 4; free >= 3 {
			body = append(body, "")
			body = append(body, c.latestLogs(r, name, width, free)...)
		}
	}
	// the tab strip, a blank row and the footer take three rows of the card
	if len(body) > height-3 {
		body = body[:max(height-3, 1)]
	}
	body = append(body, "", r.footerKeys(footer))
	return append([]string{r.tabStrip(c.tab, width)}, body...)
}

// latestLogs is the newest lines of one service, as a section.
func (c *cockpit) latestLogs(r rend, name string, width, n int) []string {
	t := r.t
	b := []string{r.section("Latest logs", name, width)}
	lines := c.buf.Recent(name, n-1)
	if len(lines) == 0 {
		return append(b, r.sp(1)+r.txt(t.muted, "no line yet"))
	}
	for _, l := range lines {
		ts := ""
		if !l.Time.IsZero() {
			ts = l.Time.Format("15:04:05")
		}
		lvl, rest := level(l.Text)
		row := r.sp(1) + r.txt(t.muted, ts) + r.sp(1)
		if lvl != "" {
			row += r.level(lvl) + r.sp(1)
		}
		b = append(b, r.pad(row+r.txt(t.fg, rest), width))
	}
	return b
}

func (c *cockpit) logsTab(m Model, r rend, name string, width, rows int) []string {
	svc, ok := c.snap.Service(name)
	b := []string{}
	if ok {
		b = append(b, c.stateLine(m, r, svc, c.insp[name], false), "")
	}
	return append(b, c.latestLogs(r, name, width, max(rows, 4))...)
}

func (c *cockpit) healthTab(m Model, r rend, name string, width int) []string {
	svc, ok := c.snap.Service(name)
	if !ok {
		return nil
	}
	ie, have := c.insp[name]
	b := []string{c.stateLine(m, r, svc, ie, have), ""}
	b = append(b, c.healthLinesN(m, r, svc, ie, have, width, 12)...)
	if have && ie.err == "" && ie.in.Status != "" {
		t := r.t
		b = append(b, "", r.sp(1)+r.txt(t.muted, "status   ")+r.txt(t.fg, ie.in.Status)+r.txt(t.muted, fmt.Sprintf("  ·  failing streak %d", ie.in.FailStreak)))
	}
	return b
}

func (c *cockpit) statsTab(m Model, r rend, name string, width int) []string {
	t := r.t
	svc, ok := c.snap.Service(name)
	if !ok {
		return nil
	}
	b := []string{c.stateLine(m, r, svc, c.insp[name], false), ""}
	s, have := c.usage(m, name)
	if !have {
		return append(b, r.sp(1)+r.txt(t.muted, "no sample: the engine is asked every 2 s for the containers around the focus,"),
			r.sp(1)+r.txt(t.muted, "and only while they run."))
	}
	sw := min(max(width-30, 8), statsKeep)
	cpu := "—"
	if s.last.HasCPU {
		cpu = fmtCPU(s.last.CPU)
	}
	b = append(b, r.section("CPU", "percent of one core · replicas summed", width),
		r.sp(1)+r.bold(t.accent, t.sparkline(s.cpuHistory(), sw, 0))+r.sp(2)+r.bold(t.fg, cpu), "")
	mem := fmtBytes(s.last.Mem)
	if s.last.MemLimit > 0 {
		mem += fmt.Sprintf(" of %s (%.0f%%)", fmtBytes(s.last.MemLimit), float64(s.last.Mem)/float64(s.last.MemLimit)*100)
	}
	b = append(b, r.section("Memory", "cache excluded", width),
		r.sp(1)+r.bold(t.accent, t.sparkline(s.memHistory(), sw, float32(max(s.last.MemLimit, 1))))+r.sp(2)+r.bold(t.fg, mem), "",
		r.sp(1)+r.txt(t.muted, fmt.Sprintf("%d samples, one every 2 s · %d container(s)", s.n, len(svc.Containers))))
	return b
}

func (c *cockpit) configTab(r rend, name string, width int) []string {
	t := r.t
	svc, ok := c.snap.Service(name)
	if !ok {
		return nil
	}
	kv := func(k, v string) string {
		return r.pad(r.sp(1)+r.txt(t.muted, padRight(k, 10))+r.txt(t.fg, v), width)
	}
	var b []string
	if svc.Image != "" {
		b = append(b, kv("image", svc.Image))
	}
	if svc.Built {
		b = append(b, kv("build", "from the build: section of the compose file"))
	}
	b = append(b, kv("replicas", fmt.Sprintf("%d desired · %d container(s)", svc.Desired, len(svc.Containers))))
	if svc.Healthcheck != "" {
		b = append(b, kv("healthcheck", svc.Healthcheck))
	}
	if len(svc.Profiles) > 0 {
		b = append(b, kv("profiles", strings.Join(svc.Profiles, ", ")))
	}
	for i, p := range svc.Ports() {
		k := ""
		if i == 0 {
			k = "ports"
		}
		b = append(b, kv(k, fmt.Sprintf("%s:%d → %d/%s", orDefault(p.Host, "0.0.0.0"), p.Public, p.Target, orDefault(p.Proto, "tcp"))))
	}
	for i, d := range svc.DependsOn {
		k := ""
		if i == 0 {
			k = "depends_on"
		}
		b = append(b, kv(k, d.Service+" ("+d.Condition+")"))
	}
	for i, wr := range svc.Watch {
		k := ""
		if i == 0 {
			k = "watch"
		}
		b = append(b, kv(k, wr.Action+" "+wr.Path))
	}
	b = append(b, "", kv("project", c.ref.Name), kv("directory", c.ref.WorkingDir))
	for i, f := range c.ref.ConfigFiles {
		k := ""
		if i == 0 {
			k = "files"
		}
		b = append(b, kv(k, f))
	}
	return b
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func (c *cockpit) inspectTab(m Model, r rend, name string, width int) []string {
	t := r.t
	svc, ok := c.snap.Service(name)
	if !ok {
		return nil
	}
	ie, have := c.insp[name]
	kv := func(k, v string) string { return r.pad(r.sp(1)+r.txt(t.muted, padRight(k, 12))+r.txt(t.fg, v), width) }
	b := []string{c.stateLine(m, r, svc, ie, have), ""}
	for _, ct := range svc.Containers {
		b = append(b, r.pad(r.sp(1)+r.txt(t.stateColor(ct.State), t.glyph(ct.State, m.spin))+r.sp(1)+r.bold(t.fg, ct.Name)+r.txt(t.muted, "  "+ct.Status), width))
	}
	if !have {
		return append(b, "", c.reading(m, r, name, "reading the engine…"))
	}
	if ie.err != "" {
		return append(b, "", r.sp(1)+r.txt(t.muted, "engine: "+ie.err))
	}
	in := ie.in
	b = append(b, "", kv("container", in.Container))
	if !in.StartedAt.IsZero() {
		b = append(b, kv("started", in.StartedAt.Format("2006-01-02 15:04:05")+" ("+since(m.now.Sub(in.StartedAt))+" ago)"))
	}
	b = append(b, kv("restarts", itoa(in.Restarts)), kv("exit code", itoa(in.ExitCode)), kv("OOM killed", strconv.FormatBool(in.OOMKilled)))
	if in.StateError != "" {
		b = append(b, kv("error", in.StateError))
	}
	if in.Status != "" {
		b = append(b, kv("health", fmt.Sprintf("%s · %d probes kept", in.Status, len(in.Probes))))
	}
	return b
}

// usageLines is the CPU / MEM row of the diagnosis: the numbers carry the information, the sparklines the trend.
func (c *cockpit) usageLines(m Model, r rend, name string, width int) []string {
	t := r.t
	s, ok := c.usage(m, name)
	if !ok {
		return nil
	}
	sw := min(max((width-34)/2, 4), 14)
	cpu := "—"
	if s.last.HasCPU {
		cpu = fmtCPU(s.last.CPU)
	}
	mem := fmtBytes(s.last.Mem)
	if s.last.MemLimit > 0 {
		mem += "/" + fmtBytes(s.last.MemLimit)
	}
	row := r.sp(1) + r.txt(t.muted, "CPU ") + r.txt(t.accent, t.sparkline(s.cpuHistory(), sw, 0)) + r.sp(1) + r.bold(t.fg, cpu) +
		r.sp(2) + r.txt(t.muted, "MEM ") + r.txt(t.accent, t.sparkline(s.memHistory(), sw, float32(max(s.last.MemLimit, 1)))) + r.sp(1) + r.bold(t.fg, mem)
	return []string{r.pad(row, width)}
}
