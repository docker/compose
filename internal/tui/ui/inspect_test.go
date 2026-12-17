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
	"errors"
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

// Regression: the Inspect and Health tabs of a service that is not in trouble
// said "reading the engine…" for ever, because the engine was only ever asked
// about services with a problem.

func healthyInspection() client.Inspection {
	return client.Inspection{
		Container: "shop-db-1", Status: "healthy", StartedAt: time.Date(2026, 12, 14, 13, 56, 22, 0, time.Local), Restarts: 2,
		Probe:  client.Probe{Test: "pg_isready", Interval: 10 * time.Second, Timeout: 5 * time.Second, Retries: 3},
		Probes: []client.ProbeResult{{Start: time.Date(2026, 12, 14, 14, 6, 10, 0, time.Local), Duration: 12 * time.Millisecond, ExitCode: 0, Output: "accepting connections"}},
	}
}

func TestInspectTabOfAHealthyServiceShowsTheEngineOutput(t *testing.T) {
	for _, sz := range [][2]int{{200, 50}, {100, 34}} {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true})
		h.fake.SetInspection("shop", "db", healthyInspection())
		h.key("enter")
		h.key("right")
		h.key("right") // db: healthy, no problem
		assert.Equal(t, h.m.ck.snap.Services[h.m.ck.focus].Name, "db")
		h.key("enter") // details
		h.keysSeq("]", "]", "]", "]", "]")
		h.waitContain("shop-db-1")
		h.mustContain("restarts")
		assert.Assert(t, !strings.Contains(h.screen(), "reading the engine"), "%dx%d", sz[0], sz[1])
	}
}

func TestHealthTabOfAHealthyServiceShowsItsProbes(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.fake.SetInspection("shop", "db", healthyInspection())
	h.keysSeq("enter", "right", "right", "enter", "]", "]")
	h.waitContain("accepting connections")
}

func TestAnEngineErrorIsShownNotAnEndlessSpinner(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	// no inspection scripted for cache: the fake answers with an error
	h.keysSeq("enter", "right", "enter")
	h.keysSeq("]", "]", "]", "]", "]")
	h.waitContain("no inspection for cache")
	assert.Assert(t, !strings.Contains(h.screen(), "reading the engine"))
}

type silentInspect struct{ client.Client }

func (silentInspect) Inspect(ctx context.Context, _ client.Ref, _ string) (client.Inspection, error) {
	defer idleGaugeOf(ctx).block()() // the engine says nothing: the harness must not wait for it
	<-ctx.Done()
	return client.Inspection{}, errors.New("cancelled")
}

func TestAnEngineThatDoesNotAnswerIsSaidSo(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, wrap: func(c client.Client) client.Client { return silentInspect{c} }})
	h.keysSeq("enter", "right", "enter", "]", "]", "]", "]", "]")
	h.mustContain("reading the engine")
	h.advance(inspectPatience + time.Second)
	h.mustContain("did not answer")
	assert.Assert(t, !strings.Contains(h.screen(), "reading the engine"))
}

func TestInspectDataIsRefreshedWhileTheTabIsOpen(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	in := healthyInspection()
	h.fake.SetInspection("shop", "db", in)
	h.keysSeq("enter", "right", "right", "enter", "]", "]", "]", "]", "]")
	h.waitContain("restarts")
	in.Restarts = 7
	h.fake.SetInspection("shop", "db", in)
	h.advance(6 * time.Second)
	h.waitContain("7")
}

// No tab of any service of the project is left reading for ever.
func TestNoTabOfNoServiceSaysReadingOnceTheEngineAnswered(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	n := len(h.m.ck.snap.Services)
	for i := 0; i < n; i++ {
		for tab := range tabNames {
			if tab > 0 {
				h.key("]")
			}
			h.advance(time.Second)
			for j := 0; j < 25 && strings.Contains(h.screen(), "reading the"); j++ {
				time.Sleep(20 * time.Millisecond)
				h.settle()
			}
			s := h.screen()
			assert.Assert(t, !strings.Contains(s, "reading the engine") && !strings.Contains(s, "reading the probe log"),
				"service %d tab %s still reading:\n%s", i, tabNames[tab], s)
		}
		h.key("]") // back to the first tab
		h.key("right")
	}
}

func TestAnUnreachableEngineIsSaidNotSpunAt(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.fake.SetPingErr(errors.New("daemon down"))
	h.fake.SetStatsErr(errors.New("daemon down"))
	snap := h.fake.Snapshots("shop")
	snap.Ref.Problem = ""
	h.m.ck.stale = true // the snapshot refresh failed: the cockpit shows the last state
	h.keysSeq("right", "right", "enter", "]", "]", "]", "]", "]")
	h.advance(30 * time.Second)
	assert.Assert(t, !strings.Contains(h.screen(), "reading the engine"), h.screen())
	h.mustContain("engine unreachable")
}

func TestHoldingAnArrowDoesNotAskTheEngineAboutEveryService(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: manyServices(200)})
	h.key("enter")
	h.advance(time.Second)
	before := len(h.fake.InspectCalls())
	for i := 0; i < 150; i++ {
		h.key("right")
	}
	assert.Assert(t, len(h.fake.InspectCalls())-before <= 1, "%d questions for 150 moves", len(h.fake.InspectCalls())-before)
	h.advance(time.Second) // the focus rests: one question
	assert.Assert(t, len(h.fake.InspectCalls())-before <= inspectMaxInFlight)
}
