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

// The project list previews the services of the selected project: its
// containers read from the engine (one Ps, no stream), at most once every
// previewTTL per project, for the project the cursor rests on.

const (
	previewTTL = 5 * time.Second
	previewMax = 100 // projects kept: the oldest answers are dropped
)

type preview struct {
	snap client.Snapshot
	err  string
	at   time.Time
}

type previewMsg struct {
	name string
	snap client.Snapshot
	err  error
	at   time.Time
}

func previewCmd(ctx context.Context, cl client.Client, ref client.Ref, now time.Time) tea.Cmd {
	return func() tea.Msg {
		snap, err := cl.Snapshot(ctx, ref)
		return previewMsg{name: ref.Name, snap: snap, err: err, at: now}
	}
}

// maybePreview starts the read of the selected project when it is due.
func (m Model) maybePreview() (Model, tea.Cmd) {
	row, ok := m.proj.selected()
	if !ok || m.opts.Client == nil || !m.engineOK {
		return m, nil
	}
	name := row.sum.Ref.Name
	if row.absent && len(row.sum.Ref.ConfigFiles) == 0 {
		return m, nil
	}
	if p, ok := m.previews[name]; ok && m.now.Sub(p.at) < previewTTL {
		return m, nil
	}
	if m.previewBusy[name] {
		return m, nil
	}
	m.previewBusy = maps.Clone(m.previewBusy)
	if m.previewBusy == nil {
		m.previewBusy = map[string]bool{}
	}
	m.previewBusy[name] = true
	return m, previewCmd(m.opts.Context, m.opts.Client, row.sum.Ref, m.now)
}

func (m Model) onPreview(msg previewMsg) Model {
	m.previewBusy = maps.Clone(m.previewBusy)
	delete(m.previewBusy, msg.name)
	p := preview{snap: msg.snap, at: msg.at}
	if msg.err != nil {
		p.err = firstLine(msg.err.Error())
	}
	m.previews = maps.Clone(m.previews)
	if m.previews == nil {
		m.previews = map[string]preview{}
	}
	m.previews[msg.name] = p
	for len(m.previews) > previewMax { // bounded: drop the oldest answer
		oldest, at := "", time.Time{}
		for n, e := range m.previews {
			if oldest == "" || e.at.Before(at) {
				oldest, at = n, e.at
			}
		}
		delete(m.previews, oldest)
	}
	return m
}

// serviceLines lists the services (or, label-only, the containers) of the previewed project.
func (m Model) previewServices(r rend, name string, width, room int) []string {
	t := r.t
	p, ok := m.previews[name]
	switch {
	case !ok:
		return []string{r.sp(1) + r.txt(t.muted, "reading the services… "+t.glyph(client.StateBuilding, m.spin))}
	case p.err != "":
		return []string{r.sp(1) + r.txt(t.muted, "services unavailable: "+p.err)}
	case len(p.snap.Services) == 0:
		return []string{r.sp(1) + r.txt(t.muted, "no service")}
	}
	var out []string
	if !m.engineOK && m.now.Sub(p.at) > 3*previewTTL {
		out = append(out, r.sp(1)+r.txt(t.warn, "as of "+since(m.now.Sub(p.at))+" ago: the engine is not answering"))
	}
	nameW := 6
	for _, s := range p.snap.Services {
		nameW = max(nameW, w(s.Name))
	}
	nameW = min(nameW, 18)
	for i, s := range p.snap.Services {
		if len(out) >= room-1 && i < len(p.snap.Services)-1 {
			out = append(out, r.sp(1)+r.txt(t.muted, fmt.Sprintf("… and %d more", len(p.snap.Services)-i)))
			break
		}
		st := s.State()
		detail := st.String()
		if s.Disabled {
			detail = "profile " + strings.Join(s.Profiles, ",")
		}
		if n := len(s.Containers); n > 1 {
			detail += fmt.Sprintf(" ×%d", n)
		}
		if ports := s.Ports(); len(ports) > 0 {
			detail += fmt.Sprintf(" :%d", ports[0].Public)
		}
		row := r.sp(1) + r.txt(t.stateColor(st), t.glyph(st, m.spin)) + r.sp(1) + r.bold(t.svc[i%8], padRight(s.Name, nameW+1)) + r.txt(t.sub, detail)
		out = append(out, r.pad(row, width))
	}
	return out
}
