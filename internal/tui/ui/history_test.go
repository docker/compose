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
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// Events older than the cockpit are history: rows in the activity panel, never
// log notes, never a refresh.

func TestHistoryEventsOnlyAddActivityRows(t *testing.T) {
	c := &cockpit{started: fake.Clock}
	old := fake.Clock.Add(-10 * time.Minute)
	c.onEvents(fake.Clock, []client.Event{
		{Time: old, Service: "api", Action: "health_status: unhealthy"},
		{Time: old.Add(time.Second), Service: "db", Action: "die", ExitCode: "1"},
		{Time: old.Add(2 * time.Second), Service: "web", Action: "oom"},
	})
	assert.Assert(t, !c.refreshDue, "history must not trigger a snapshot refresh")
	assert.Assert(t, c.buf == nil)  // no log note was written: the buffer was never even needed
	assert.Equal(t, len(c.acts), 2) // unhealthy, exit; oom is not history-worthy
}

func TestLiveEventsStillRefreshAndNote(t *testing.T) {
	c := newCockpit(Options{Clock: func() time.Time { return fake.Clock }}, client.Ref{Name: "p"}, 1)
	c.onEvents(fake.Clock, []client.Event{{Time: fake.Clock.Add(time.Second), Service: "db", Action: "die", ExitCode: "1"}})
	assert.Assert(t, c.refreshDue)
	assert.Equal(t, c.buf.Len(), 1) // "exited with code 1"
	// an event a second before the cockpit opened is still live (clock skew of a remote daemon)
	c = newCockpit(Options{Clock: func() time.Time { return fake.Clock }}, client.Ref{Name: "p"}, 1)
	c.onEvents(fake.Clock, []client.Event{{Time: fake.Clock.Add(-time.Second), Service: "db", Action: "die", ExitCode: "1"}})
	assert.Assert(t, c.refreshDue)
}

func TestHistoryStartsWithinThreeSecondsAreOneRow(t *testing.T) {
	c := &cockpit{started: fake.Clock}
	base := fake.Clock.Add(-10 * time.Minute)
	var evs []client.Event
	for i, s := range []string{"db", "cache", "api"} {
		evs = append(evs, client.Event{Time: base.Add(time.Duration(i) * time.Second), Service: s, Action: "start"})
	}
	evs = append(evs, client.Event{Time: base.Add(time.Minute), Service: "queue", Action: "start"})
	c.onEvents(fake.Clock, evs)
	assert.Equal(t, len(c.acts), 2)
	assert.Equal(t, c.acts[1].text, "started 3 containers")
	assert.Equal(t, c.acts[1].target, "db, cache, api")
	assert.Equal(t, c.acts[0].text, "started 1 container")
}

func TestHistoryIsBounded(t *testing.T) {
	c := &cockpit{started: fake.Clock}
	var evs []client.Event
	for i := 0; i < 300; i++ {
		evs = append(evs, client.Event{Time: fake.Clock.Add(-time.Duration(400-i) * time.Minute), Service: fmt.Sprintf("s%d", i), Action: "die", ExitCode: "2"})
	}
	c.onEvents(fake.Clock, evs)
	assert.Equal(t, len(c.acts), 200)
}

func TestBuildOwnerOnlyCreditsServicesThatBuild(t *testing.T) {
	c := &cockpit{snap: client.Snapshot{Services: []client.Service{{Name: "api", Image: "x"}, {Name: "web", Built: true}}}}
	assert.Equal(t, c.buildOwner("api"), "web") // `up api` builds web, its dependency
	assert.Equal(t, c.buildOwner("web"), "web")
	c.snap.Services = append(c.snap.Services, client.Service{Name: "cli", Built: true})
	assert.Equal(t, c.buildOwner("api"), "") // two services build: no way to tell
}

func TestPaletteUnpausesAPausedService(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	snap := h.fake.Snapshots("shop")
	snap.Services[1].Containers[0].State = client.StatePaused // cache
	h.fake.SetSnapshot(snap)
	h.key("enter")
	h.advance(6 * time.Second)
	h.keysSeq("ctrl+p")
	h.typeText("pause cache")
	h.mustContain("docker compose unpause cache")
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose unpause cache"})
}

func TestPreviewStaleMarkerOnlyWhenTheEngineIsDown(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
	h.advance(time.Second)
	h.advance(time.Second)
	h.advance(30 * time.Second) // an old entry, the engine fine: it is refreshed, never flagged
	assert.Assert(t, !h.contains("not answering"))
	h.m.engineOK = false
	h.fake.SetPingErr(errors.New("daemon down")) // the refresh of the list finds it down too
	h.advance(30 * time.Second)
	h.mustContain("not answering")
}
