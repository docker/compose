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
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// Iteration 19: CPU and memory on the tiles, from one-shot Engine stats.

func TestTilesShowCPUAndMemory(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.advance(3 * time.Second) // first sample: memory only, CPU needs a second one
	h.mustContain("212M")
	h.mustContain("—")
	h.advance(3 * time.Second)
	h.mustContain("118M") // the queue: memory is stable, CPU wobbles around 64%
	assert.Assert(t, strings.Contains(h.screen(), "%"), h.screen())
	assert.Equal(t, len(h.m.ck.stats["worker"].cpuHistory()), 2) // replicas are summed into one history
	// the compact layout has no room for it
	h = newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
	h.key("enter")
	h.advance(3 * time.Second)
	assert.Assert(t, !strings.Contains(h.screen(), "212M"))
}

func manyServices(n int) *fake.Fake {
	f := fake.New()
	ref := client.Ref{Name: "many", WorkingDir: "/srv/many", ConfigFiles: []string{"/srv/many/compose.yaml"}}
	var svcs []client.Service
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("svc%03d", i)
		id := "id" + name
		svcs = append(svcs, client.Service{Name: name, Desired: 1, Containers: []client.Container{{ID: id, Name: "many-" + name + "-1", Number: 1, State: client.StateRunning}}})
		f.SetStats(id, client.Usage{CPU: 1, Mem: 1 << 20})
	}
	f.AddProject(client.ProjectSummary{Ref: ref, Status: fmt.Sprintf("running(%d)", n), Running: n}, client.Snapshot{Loaded: true, Services: svcs}, nil, "/srv/many/compose.yaml")
	f.SetHere(&ref)
	return f
}

func TestStatsArePolledOnlyForTheNearbyContainers(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: manyServices(200)})
	h.key("enter")
	for i := 0; i < 4; i++ {
		h.advance(3 * time.Second)
	}
	calls := h.fake.StatsCalls()
	assert.Assert(t, len(calls) >= 3, "%d polls", len(calls))
	for _, ids := range calls {
		assert.Assert(t, len(ids) <= statsMaxIDs, "%d ids", len(ids))
		assert.Equal(t, ids[0], "idsvc000") // the focused service comes first
		seen := map[string]bool{}
		for _, id := range ids {
			assert.Assert(t, !seen[id], "%s asked twice in %v", id, ids)
			seen[id] = true
		}
	}
	h.key("end") // moving the focus far away moves the poll with it
	for i := 0; i < 20; i++ {
		h.key("right")
	}
	h.advance(3 * time.Second)
	last := h.fake.StatsCalls()
	assert.Assert(t, last[len(last)-1][0] != "idsvc000")
}

func TestStatsFailureShowsNothingInsteadOfStaleNumbers(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.advance(3 * time.Second)
	h.mustContain("212M")
	h.fake.SetStatsErr(errors.New("daemon says no"))
	h.advance(3 * time.Second)
	h.advance(9 * time.Second)
	assert.Assert(t, !strings.Contains(h.screen(), "212M"), "numbers older than %s are not shown", statsFreshAt)
	h.fake.SetStatsErr(nil)
	h.advance(3 * time.Second)
	h.mustContain("212M")
}

func TestBuildStepShownOnTheTile(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	c := h.m.ck.clone()
	c.noteBuildStep(true, "#9 [web build 6/9] RUN npm run build", "")
	h.m.ck = c
	h.mustContain("building 6/9")
	c = h.m.ck.clone()
	c.noteBuildStep(true, "#11 [api 2/5] COPY . .", "")
	assert.DeepEqual(t, c.building, map[string][2]int{"web": {6, 9}, "api": {2, 5}})
	c.noteBuildStep(false, "#1 [x 1/2]", "") // only builder output counts
	c.noteBuildStep(true, "#1 [internal] load build definition", "")
	c.noteBuildStep(true, "#10 [ 5/13] RUN sleep 1", "worker") // a single-stage build has no name: the operation's service
	assert.Equal(t, c.building["worker"], [2]int{5, 13})
	delete(c.building, "worker")
	assert.Equal(t, len(c.building), 2)
}

func TestSparklineAndFormats(t *testing.T) {
	th := NewTheme(true)
	assert.Equal(t, th.sparkline([]float32{0, 50, 100}, 5, 100), "  ▁▅█")
	th.ASCII = true
	assert.Equal(t, th.sparkline([]float32{0, 100}, 2, 0), "_#")
	assert.Equal(t, fmtCPU(0.44), "0.4%")
	assert.Equal(t, fmtCPU(38.4), "38%")
	assert.Equal(t, fmtBytes(212<<20), "212M")
	assert.Equal(t, fmtBytes(1536<<20), "1.5G")
	s := series{}
	for i := 0; i < statsKeep+5; i++ {
		s = s.push(client.Usage{CPU: float64(i), Mem: uint64(i)}, time.Time{})
	}
	assert.Equal(t, len(s.cpuHistory()), statsKeep) // bounded
	assert.Equal(t, s.cpuHistory()[statsKeep-1], float32(statsKeep+4))
}

func TestAServiceIsSampledWholeOrNotAtAll(t *testing.T) {
	f := manyServices(5)
	snap := f.Snapshots("many")
	for i := range snap.Services { // 5 replicas each: 12 ids hold two services and a half
		for r := 2; r <= 5; r++ {
			snap.Services[i].Containers = append(snap.Services[i].Containers, client.Container{ID: fmt.Sprintf("%s-%d", snap.Services[i].Containers[0].ID, r), State: client.StateRunning})
		}
	}
	f.SetSnapshot(snap)
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: f})
	h.key("enter")
	ids := h.m.ck.statsTargets()
	assert.Equal(t, len(ids), 10) // two whole services, not 12
}

func TestStoppedServiceShowsNoMetrics(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.advance(3 * time.Second)
	h.mustContain("212M")
	snap := h.fake.Snapshots("shop")
	snap.Services[0].Containers[0].State = client.StateExited
	h.fake.SetSnapshot(snap)
	h.advance(6 * time.Second)
	assert.Assert(t, !strings.Contains(h.screen(), "212M"))
}
