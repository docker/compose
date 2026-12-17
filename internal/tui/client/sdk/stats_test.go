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

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/api/types/container"
	mobyclient "github.com/moby/moby/client"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

// statsEngine answers ContainerStats with scripted records, in order, per container.
type statsEngine struct {
	mu      sync.Mutex
	records map[string][]container.StatsResponse
	calls   map[string]int
	oneShot bool
}

func (e *statsEngine) Ping(context.Context, mobyclient.PingOptions) (mobyclient.PingResult, error) {
	return mobyclient.PingResult{}, nil
}

func (e *statsEngine) ServerVersion(context.Context, mobyclient.ServerVersionOptions) (mobyclient.ServerVersionResult, error) {
	return mobyclient.ServerVersionResult{Version: "29.0.0"}, nil
}

func (e *statsEngine) ContainerInspect(context.Context, string, mobyclient.ContainerInspectOptions) (mobyclient.ContainerInspectResult, error) {
	return mobyclient.ContainerInspectResult{}, errors.New("not scripted")
}

func (e *statsEngine) ContainerStats(_ context.Context, id string, o mobyclient.ContainerStatsOptions) (mobyclient.ContainerStatsResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.oneShot = !o.Stream && !o.IncludePreviousSample
	recs, ok := e.records[id]
	if !ok {
		return mobyclient.ContainerStatsResult{}, errors.New("no such container")
	}
	i := min(e.calls[id], len(recs)-1)
	e.calls[id]++
	b, _ := json.Marshal(recs[i])
	return mobyclient.ContainerStatsResult{Body: io.NopCloser(strings.NewReader(string(b)))}, nil
}

func rec(total, system uint64, cpus uint32, usage, inactive, limit uint64, v2 bool) container.StatsResponse {
	r := container.StatsResponse{OSType: "linux"}
	r.CPUStats.CPUUsage.TotalUsage = total
	r.CPUStats.SystemUsage = system
	r.CPUStats.OnlineCPUs = cpus
	r.MemoryStats.Usage = usage
	r.MemoryStats.Limit = limit
	key := "total_inactive_file"
	if v2 {
		key = "inactive_file"
	}
	r.MemoryStats.Stats = map[string]uint64{key: inactive}
	return r
}

func newStatsClient(e *statsEngine) *Client {
	e.calls = map[string]int{}
	return &Client{cfg: Config{Engine: e}, cpu: map[string]cpuSample{}}
}

func TestStatsPercentFromTwoSamples(t *testing.T) {
	e := &statsEngine{records: map[string][]container.StatsResponse{
		// 2 CPUs; the container used 40 of the 1000 system ticks: 40/1000 * 2 * 100 = 8 %
		"v2": {rec(100, 1000, 2, 300<<20, 100<<20, 512<<20, true), rec(140, 2000, 2, 300<<20, 100<<20, 512<<20, true)},
		"v1": {rec(0, 0, 0, 80<<20, 30<<20, 0, false), rec(50, 100, 0, 80<<20, 30<<20, 0, false)},
	}}
	c := newStatsClient(e)
	first, err := c.Stats(t.Context(), []string{"v2", "v1"})
	assert.NilError(t, err)
	assert.Assert(t, e.oneShot, "the stream and the previous-sample options block the daemon")
	assert.Assert(t, first[0].OK && !first[0].HasCPU) // the first sample has memory only
	assert.Equal(t, first[0].Mem, uint64(200<<20))    // cgroup v2: inactive_file is cache
	assert.Equal(t, first[0].MemLimit, uint64(512<<20))
	assert.Equal(t, first[1].Mem, uint64(50<<20)) // cgroup v1: total_inactive_file
	second, err := c.Stats(t.Context(), []string{"v2", "v1"})
	assert.NilError(t, err)
	assert.Assert(t, second[0].HasCPU)
	assert.Equal(t, int(second[0].CPU*10), 80)
	assert.Equal(t, int(second[1].CPU), 50) // no online_cpus and no per-cpu list: one CPU
}

func TestStatsOneBadContainerDoesNotFailTheOthers(t *testing.T) {
	e := &statsEngine{records: map[string][]container.StatsResponse{"a": {rec(1, 1, 1, 10, 0, 100, true)}}}
	c := newStatsClient(e)
	got, err := c.Stats(t.Context(), []string{"gone", "a"})
	assert.NilError(t, err)
	assert.Assert(t, !got[0].OK)
	assert.Equal(t, got[0].ID, "gone")
	assert.Assert(t, got[1].OK)
}

func TestStatsWindowsIsUnknownAndStateIsPruned(t *testing.T) {
	win := rec(1, 1, 1, 10, 0, 100, true)
	win.OSType = "windows"
	e := &statsEngine{records: map[string][]container.StatsResponse{"w": {win}, "a": {rec(1, 1, 1, 10, 0, 100, true)}, "b": {rec(1, 1, 1, 10, 0, 100, true)}}}
	c := newStatsClient(e)
	got, _ := c.Stats(t.Context(), []string{"w"})
	assert.Assert(t, !got[0].OK)
	_, _ = c.Stats(t.Context(), []string{"a", "b"})
	_, _ = c.Stats(t.Context(), []string{"a"})
	assert.Equal(t, len(c.cpu), 1) // b is no longer shown: its sample is dropped
}

func TestStatsCounterResetGivesNoCPU(t *testing.T) {
	e := &statsEngine{records: map[string][]container.StatsResponse{"a": {rec(900, 9000, 1, 1, 0, 1, true), rec(10, 100, 1, 1, 0, 1, true)}}}
	c := newStatsClient(e)
	_, _ = c.Stats(t.Context(), []string{"a"})
	got, _ := c.Stats(t.Context(), []string{"a"}) // the container restarted: its counters went back
	assert.Assert(t, got[0].OK && !got[0].HasCPU)
}

var _ client.Client = (*Client)(nil)

func TestStatsAContainerAskedTwiceIsSampledOnce(t *testing.T) {
	e := &statsEngine{records: map[string][]container.StatsResponse{"a": {rec(1, 1, 1, 10, 0, 100, true)}}}
	c := newStatsClient(e)
	got, err := c.Stats(t.Context(), []string{"a", "a"})
	assert.NilError(t, err)
	assert.Equal(t, e.calls["a"], 1)
	assert.Assert(t, got[0].OK && got[1].OK)
}
