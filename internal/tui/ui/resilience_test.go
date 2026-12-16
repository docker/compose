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
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// Criterion 8, resilience: four scenarios, each shows an explicit state,
// does not crash and recovers by itself.

func TestEngineLostMidSessionThenBack(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.key("enter")
	h.fake.SetPingErr(errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock"))
	h.advance(6 * time.Second) // the periodic refresh fails
	h.waitContain("engine unreachable")
	h.mustContain("showing the last known state")
	h.key("r") // actions are disabled while stale
	h.mustContain("actions are disabled")
	assert.Equal(t, len(h.fake.Calls()), 0)
	h.fake.SetPingErr(nil)
	h.advance(4 * time.Second) // retry every 3 s
	h.waitContain("● engine")
	assert.Assert(t, !h.contains("showing the last known state"), h.screen())
}

func TestCrashLoopIsFlaggedWithAnExplicitState(t *testing.T) {
	f := fake.Shop()
	snap := f.Snapshots("shop")
	snap.Services[7].Containers[0].State = client.StateRestarting
	f.SetSnapshot(snap)
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: f})
	h.key("enter")
	h.mustContain("8↻worker×2")
	h.mustContain("problem 1 of 2")
	h.fake.Emit(client.Event{Service: "worker", Action: "die", ExitCode: "137", Time: fake.Clock})
	h.waitContain("worker exited with code 137")
}

func TestProjectDeletedUnderTheTUI(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.key("enter")
	snap := h.fake.Snapshots("shop")
	for i := range snap.Services {
		snap.Services[i].Containers = nil // `down` from another shell
	}
	h.fake.SetSnapshot(snap)
	h.fake.Emit(client.Event{Service: "api", Action: "destroy"})
	h.waitFor("the event", func() bool { return h.m.ck.refreshDue })
	h.advance(time.Second)
	h.waitContain("launchpad")
	h.mustContain("is not running")
	h.mustContain("up -d")
	h.mustContain("· api")
}
