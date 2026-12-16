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
	"context"
	"sync/atomic"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The project list follows the engine on its own: a stack started from another
// terminal shows up without pressing r, and the selection stays on the project
// it was on when the rows move.
func TestTheProjectListRefreshesItself(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
	selected := func() string {
		row, _ := h.m.proj.selected()
		return row.sum.Ref.Name
	}
	h.key("down")
	before := selected()
	ref := client.Ref{Name: "aaa-new", WorkingDir: "/srv/aaa", ConfigFiles: []string{"/srv/aaa/compose.yaml"}}
	h.fake.AddProject(client.ProjectSummary{Ref: ref, Status: "running(1)", Running: 1}, client.Snapshot{Loaded: true}, nil)
	for i := 0; i < 5; i++ {
		h.advance(time.Second)
	}
	h.mustContain("aaa-new")
	assert.Equal(t, selected(), before)
}

// The pace of the refresh follows the engine: 2 s when it answers at once, up
// to 5 s when it is slow.
func TestTheProjectRefreshFollowsTheEngineSpeed(t *testing.T) {
	for took, want := range map[time.Duration]time.Duration{
		0: 2 * time.Second, 50 * time.Millisecond: 2 * time.Second, 300 * time.Millisecond: 3 * time.Second,
		900 * time.Millisecond: 5 * time.Second, 4 * time.Second: 5 * time.Second,
	} {
		assert.Equal(t, projectsEvery(took), want, "took %v", took)
	}
}

type countingProjects struct {
	client.Client
	reads atomic.Int32
}

func (c *countingProjects) Projects(ctx context.Context) ([]client.ProjectSummary, error) {
	c.reads.Add(1)
	return c.Client.Projects(ctx)
}

// An overlay holds the rows still: the list is not read while it is open, and
// is read again as soon as it closes.
func TestTheListIsNotReadUnderAnOverlay(t *testing.T) {
	var cc *countingProjects
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true, wrap: func(c client.Client) client.Client {
		cc = &countingProjects{Client: c}
		return cc
	}})
	h.key("?")
	h.settle()
	before := cc.reads.Load()
	for i := 0; i < 6; i++ {
		h.advance(time.Second)
	}
	assert.Equal(t, cc.reads.Load(), before)
	h.key("esc")
	h.advance(time.Second)
	assert.Assert(t, cc.reads.Load() > before)
}
