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
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// CPU and memory of the services (gap G1: one-shot Engine stats, polled for
// the containers that are shown only). Everything here is plain data: the poll
// is a tea.Cmd started from the tick, the answer a message.

const (
	statsEvery   = 2 * time.Second
	statsMaxIDs  = 12
	statsKeep    = 32 // samples kept per service: the sparklines' width
	statsFreshAt = 10 * time.Second
)

// series is the recent history of one service, replicas summed. It is a value
// type, copied on update like the rest of the cockpit.
type series struct {
	cpu, mem [statsKeep]float32 // oldest first once full; n valid entries
	n        int
	last     client.Usage // the newest sample, replicas summed
	at       time.Time
}

func (s series) push(u client.Usage, at time.Time) series {
	if s.n == statsKeep {
		copy(s.cpu[:], s.cpu[1:])
		copy(s.mem[:], s.mem[1:])
		s.n--
	}
	s.cpu[s.n], s.mem[s.n] = float32(u.CPU), float32(u.Mem)
	s.n++
	s.last, s.at = u, at
	return s
}

func (s series) cpuHistory() []float32 { return s.cpu[:s.n] }
func (s series) memHistory() []float32 { return s.mem[:s.n] }

type statsMsg struct {
	sess  int
	ids   []string
	usage []client.Usage
	err   error
}

func statsCmd(ctx context.Context, cl client.Client, sess int, ids []string) tea.Cmd {
	return func() tea.Msg {
		u, err := cl.Stats(ctx, ids)
		return statsMsg{sess: sess, ids: ids, usage: u, err: err}
	}
}

// statsTargets lists the containers worth sampling: the running ones of the
// focused service first, then of its neighbours, at most statsMaxIDs. A
// project with 200 services therefore costs the same as one with 12.
func (c *cockpit) statsTargets() []string {
	var ids []string
	n := len(c.snap.Services)
	add := func(i int) {
		var own []string
		for _, ct := range c.snap.Services[i].Containers {
			if sampled(ct.State) && ct.ID != "" {
				own = append(own, ct.ID)
			}
		}
		// a service is sampled whole or not at all (a partial sum would undercount),
		// except the focused one, which always gets its turn
		if len(ids)+len(own) <= statsMaxIDs || len(ids) == 0 {
			ids = append(ids, own[:min(len(own), statsMaxIDs)]...)
		}
	}
	for d := 0; d < n && len(ids) < statsMaxIDs; d++ {
		if i := c.focus + d; i < n {
			add(i)
		}
		if i := c.focus - d; d > 0 && i >= 0 {
			add(i)
		}
	}
	return ids
}

// maybePollStats starts a poll when one is due.
func (c *cockpit) maybePollStats(m *Model) []tea.Cmd {
	if !c.have || c.stale || c.statsBusy || m.now.Sub(c.lastStats) < statsEvery || !m.engineOK {
		return nil
	}
	ids := c.statsTargets()
	if len(ids) == 0 {
		return nil
	}
	cc := c.clone()
	cc.statsBusy, cc.lastStats = true, m.now
	m.ck = cc
	return []tea.Cmd{statsCmd(m.opts.Context, m.opts.Client, c.id, ids)}
}

// onStats folds a sample in: per service, replicas summed.
func (c *cockpit) onStats(m Model, msg statsMsg) Model {
	cc := c.clone()
	cc.statsBusy = false
	if msg.err != nil {
		m.ck = cc
		return m
	}
	byID := make(map[string]client.Usage, len(msg.usage))
	for _, u := range msg.usage {
		byID[u.ID] = u
	}
	stats := maps.Clone(cc.stats)
	if stats == nil {
		stats = map[string]series{}
	}
	names := make(map[string]bool, len(cc.snap.Services))
	for _, svc := range cc.snap.Services {
		names[svc.Name] = true
		// replicas are summed, and only when every running one was sampled: a partial sum would undercount
		var sum client.Usage
		need, got, withCPU := 0, 0, 0
		for _, ct := range svc.Containers {
			if !sampled(ct.State) {
				continue
			}
			need++
			if u, ok := byID[ct.ID]; ok && u.OK {
				got++
				sum.Mem += u.Mem
				sum.MemLimit += u.MemLimit
				sum.CPU += u.CPU
				if u.HasCPU {
					withCPU++
				}
			}
		}
		if need > 0 && got == need {
			sum.OK, sum.HasCPU = true, withCPU == got
			if !sum.HasCPU {
				sum.CPU = 0
			}
			stats[svc.Name] = stats[svc.Name].push(sum, m.now)
		}
	}
	for name := range stats { // services that left the project
		if !names[name] {
			delete(stats, name)
		}
	}
	cc.stats = stats
	m.ck = cc
	return m
}

// usage returns the newest sample of a service when it is fresh enough to show.
func (c *cockpit) usage(m Model, name string) (series, bool) {
	s, ok := c.stats[name]
	if !ok || m.now.Sub(s.at) > statsFreshAt {
		return series{}, false
	}
	if svc, ok := c.snap.Service(name); ok {
		for _, ct := range svc.Containers {
			if sampled(ct.State) {
				return s, true
			}
		}
	}
	return series{}, false // stopped: the numbers of the last sample would lie
}

func fmtCPU(p float64) string {
	if p < 10 {
		return fmt.Sprintf("%.1f%%", p)
	}
	return fmt.Sprintf("%.0f%%", p)
}

func fmtBytes(b uint64) string {
	const k = 1024
	switch {
	case b >= k*k*k:
		return fmt.Sprintf("%.1fG", float64(b)/(k*k*k))
	case b >= k*k:
		return fmt.Sprintf("%.0fM", float64(b)/(k*k))
	case b >= k:
		return fmt.Sprintf("%.0fK", float64(b)/k)
	}
	return fmt.Sprintf("%dB", b)
}

// cpuText is the CPU figure: "—" until the second sample gives one.
func (s series) cpuText() string {
	if s.last.HasCPU {
		return fmtCPU(s.last.CPU)
	}
	return "—"
}

// metrics is the tile's "38% 212M": CPU needs two samples, so it shows "—"
// until the second one. It degrades to the CPU alone, then to nothing, as the
// tile narrows.
func metrics(s series, avail int) string {
	cpu := s.cpuText()
	full := cpu + " " + fmtBytes(s.last.Mem)
	switch {
	case w(full) <= avail:
		return full
	case w(cpu) <= avail:
		return cpu
	}
	return ""
}

var sparkRunes = []rune("▁▂▃▄▅▆▇█")

// sparkline draws the last width values, scaled to max (0 = their maximum).
// Without Unicode it uses ASCII levels; the numbers beside it carry the
// information, the shape only helps.
func (t Theme) sparkline(vals []float32, width int, ceiling float32) string {
	if width <= 0 {
		return ""
	}
	if len(vals) > width {
		vals = vals[len(vals)-width:]
	}
	if ceiling <= 0 {
		for _, v := range vals {
			ceiling = max(ceiling, v)
		}
	}
	levels := sparkRunes
	if t.ASCII {
		levels = []rune("_.-=#")
	}
	var sb strings.Builder
	sb.WriteString(strings.Repeat(" ", width-len(vals)))
	for _, v := range vals {
		i := 0
		if ceiling > 0 {
			i = min(int(v/ceiling*float32(len(levels)-1)+0.5), len(levels)-1)
		}
		sb.WriteRune(levels[max(i, 0)])
	}
	return sb.String()
}

// sampled tells the states in which the engine has live counters.
func sampled(s client.State) bool {
	switch s {
	case client.StateRunning, client.StateHealthy, client.StateUnhealthy, client.StateStarting, client.StateRestarting:
		return true
	}
	return false
}
