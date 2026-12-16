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
	"slices"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// bigProject is the criterion-5 fixture: 60 services, one container each.
func bigProject() *fake.Fake {
	f := fake.New()
	ref := client.Ref{Name: "big", WorkingDir: "/srv/big", ConfigFiles: []string{"/srv/big/compose.yaml"}}
	var svcs []client.Service
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("svc%02d", i)
		svcs = append(svcs, client.Service{Name: name, Desired: 1, Containers: []client.Container{{Name: "big-" + name + "-1", Number: 1, State: client.StateRunning}}})
	}
	f.AddProject(client.ProjectSummary{Ref: ref, Status: "running(60)", Running: 60}, client.Snapshot{Loaded: true, Services: svcs}, nil, "/srv/big/compose.yaml")
	f.SetHere(&ref)
	return f
}

// frameBudget is the wall-clock budget of a key-to-frame measurement. It is
// loose on purpose: CI runs the suite with -race on shared runners, where these
// measurements take twice what they do on a laptop (about 65 ms against 30 ms);
// a regression worth catching is far above it.
const frameBudget = 150 * time.Millisecond

// Criterion 5: key-to-frame latency with 60 containers while 2 000 lines/s
// arrive (the UI is woken ~30 times a second, so ~66 lines per batch): p95 of
// handling one batch plus rendering the frame stays under frameBudget, and the
// log memory stays under its cap.
func TestResponsivenessWithChattyLogs(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: bigProject()})
	h.key("enter")
	assert.Equal(t, len(h.m.ck.snap.Services), 60)
	const batches = 400 // 13 s of traffic at 30 batches/s
	var durations []time.Duration
	base := fake.Clock
	for b := 0; b < batches; b++ {
		items := make([]client.LogLine, 0, 66)
		for i := 0; i < 66; i++ {
			n := b*66 + i
			items = append(items, client.LogLine{Time: base.Add(time.Duration(n) * time.Millisecond), Service: fmt.Sprintf("svc%02d", n%60), Text: fmt.Sprintf("INFO request %d handled in 12ms", n)})
		}
		start := time.Now()
		mm, _ := h.m.Update(logsMsg{id: h.m.ck.id, b: batch[client.LogLine]{items: items}})
		h.m = mm.(Model)
		_ = h.m.View()
		durations = append(durations, time.Since(start))
	}
	slices.SortFunc(durations, func(a, b time.Duration) int { return int(a - b) })
	p95 := durations[len(durations)*95/100]
	t.Logf("p50=%v p95=%v max=%v lines in memory=%d", durations[len(durations)/2], p95, durations[len(durations)-1], h.m.ck.buf.Len())
	assert.Assert(t, p95 < frameBudget, "p95 %v", p95)
	assert.Assert(t, h.m.ck.buf.Len() <= 60*500, "bounded by the per-service cap")
	// a key press while logs flow
	start := time.Now()
	h.m.Update(keyMsg("down"))
	_ = h.m.View()
	assert.Assert(t, time.Since(start) < frameBudget)
}
