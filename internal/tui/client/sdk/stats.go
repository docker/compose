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

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/moby/moby/api/types/container"
	mobyclient "github.com/moby/moby/client"

	"github.com/docker/compose/v5/internal/tui/client"
)

var errNoEngine = errors.New("no engine client")

// cpuSample is what the next sample is compared with to get a CPU percentage.
type cpuSample struct{ total, system uint64 }

const (
	statsTimeout     = 1500 * time.Millisecond
	statsConcurrency = 4
)

// Stats implements client.Client: one one-shot Engine sample per container
// (never the streaming call, never IncludePreviousSample, which makes the
// daemon wait a second). The CPU percentage is the delta with the previous
// sample of the same container, kept here; samples of containers that are no
// longer asked for are dropped, so the memory stays bounded.
func (c *Client) Stats(ctx context.Context, ids []string) ([]client.Usage, error) {
	if c.cfg.Engine == nil {
		return nil, errNoEngine
	}
	// one sample per container: two concurrent samples of the same one would be compared with each other
	first := map[string]int{}
	out := make([]client.Usage, len(ids))
	var wg sync.WaitGroup
	sem := make(chan struct{}, statsConcurrency)
	for i, id := range ids {
		out[i].ID = id
		if _, dup := first[id]; dup {
			continue
		}
		first[id] = i
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() { _ = recover() }() // a bad answer from a daemon must not take the TUI down
			out[i] = c.sample(ctx, id)
		}()
	}
	wg.Wait()
	for i, id := range ids {
		if j := first[id]; j != i {
			out[i] = out[j]
		}
	}
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	c.mu.Lock()
	for id := range c.cpu {
		if !keep[id] {
			delete(c.cpu, id)
		}
	}
	c.mu.Unlock()
	return out, ctx.Err()
}

func (c *Client) sample(ctx context.Context, id string) client.Usage {
	u := client.Usage{ID: id}
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	res, err := c.cfg.Engine.ContainerStats(ctx, id, mobyclient.ContainerStatsOptions{})
	if err != nil {
		return u
	}
	defer func() { _ = res.Body.Close() }()
	var st container.StatsResponse
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		return u
	}
	return c.usageOf(id, st)
}

// usageOf turns a stats record into a usage, remembering the CPU counters.
func (c *Client) usageOf(id string, st container.StatsResponse) client.Usage {
	u := client.Usage{ID: id}
	if st.OSType == "windows" {
		return u // the engine reports other counters there: shown as unknown
	}
	u.Mem, u.MemLimit = memoryOf(st.MemoryStats)
	u.OK = true
	cur := cpuSample{total: st.CPUStats.CPUUsage.TotalUsage, system: st.CPUStats.SystemUsage}
	c.mu.Lock()
	prev, seen := c.cpu[id]
	c.cpu[id] = cur
	c.mu.Unlock()
	if !seen || cur.system <= prev.system || cur.total < prev.total {
		return u // first sample (or a restarted container): no delta yet
	}
	cpus := float64(st.CPUStats.OnlineCPUs)
	if cpus == 0 {
		cpus = float64(len(st.CPUStats.CPUUsage.PercpuUsage))
	}
	if cpus == 0 {
		cpus = 1
	}
	u.CPU = float64(cur.total-prev.total) / float64(cur.system-prev.system) * cpus * 100
	u.HasCPU = true
	return u
}

// memoryOf is the usage without the page cache, like `docker stats`:
// cgroup v2 reports inactive_file, v1 total_inactive_file.
func memoryOf(m container.MemoryStats) (used, limit uint64) {
	used = m.Usage
	cache := m.Stats["inactive_file"]
	if cache == 0 {
		cache = m.Stats["total_inactive_file"]
	}
	if cache < used {
		used -= cache
	}
	return used, m.Limit
}
