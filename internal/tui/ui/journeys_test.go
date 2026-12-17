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
	"slices"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// The keystroke budget N (UX_PROPOSALS §1.6): at most 6 per journey and 20
// for the six journeys together, counted from the first frame, which is the
// project list with the project of the working directory preselected.

func stoppedShop() *fake.Fake {
	f := fake.Shop()
	snap := fake.Shop().Snapshots("shop")
	for i := range snap.Services {
		snap.Services[i].Containers = nil
	}
	f.SetSnapshot(snap)
	return f
}

func TestJourneyBudget(t *testing.T) {
	type journey struct {
		name  string
		fake  func() *fake.Fake
		keys  []string
		check func(t *testing.T, h *harness)
	}
	journeys := []journey{
		{"J1 start the stack", stoppedShop, []string{"enter", "U", "enter"}, func(t *testing.T, h *harness) {
			assert.Assert(t, slices.Contains(h.fake.Calls(), "docker compose up -d"), "%v", h.fake.Calls())
			h.mustContain("up")
		}},
		{"J2 why is api unhealthy", nil, []string{"enter", "!"}, func(t *testing.T, h *harness) {
			h.mustContain("Why is api unhealthy?")
			h.mustContain("curl -fsS http://localhost:8080/health") // the probe
			h.mustContain("503 Service Unavailable")                // its output
			h.mustContain("amqp: dial tcp queue:5672")              // api's recent errors
		}},
		{"J3 logs of api, db, worker", nil, []string{"enter", "1", "3", "8"}, func(t *testing.T, h *harness) {
			s := h.screen()
			assert.Assert(t, strings.Contains(s, "logs · api, db, worker"), s)
			assert.Assert(t, !strings.Contains(s, "│ info Ready to start client"), "queue lines must be hidden")
		}},
		{"J4 restart worker", nil, []string{"enter", "r", "8"}, func(t *testing.T, h *harness) {
			assert.Assert(t, slices.Contains(h.fake.Calls(), "docker compose restart worker"), "%v", h.fake.Calls())
			h.mustContain("restart")
			h.waitContain("1 resources") // the operation finished, with its progress folded in
		}},
		{"J5 watch", nil, []string{"enter", "W"}, func(t *testing.T, h *harness) {
			assert.Assert(t, slices.Contains(h.fake.Calls(), "docker compose watch"), "%v", h.fake.Calls())
			h.mustContain("watch")
		}},
	}
	total := 0
	for _, j := range journeys {
		t.Run(j.name, func(t *testing.T) {
			var f *fake.Fake
			if j.fake != nil {
				f = j.fake()
			}
			h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true, fake: f})
			h.keysSeq(j.keys...)
			j.check(t, h)
			assert.Assert(t, h.keys <= 6, "%s took %d keys", j.name, h.keys)
			total += h.keys
		})
	}
	t.Run("J6 clean up", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
		h.keysSeq("enter", "D")
		h.mustContain("docker compose down --remove-orphans")
		h.send(armMsg{id: h.m.ov.cf.id}) // the 1 s arming delay
		h.key("y")
		assert.Assert(t, slices.Contains(h.fake.Calls(), "docker compose down --remove-orphans"), "%v", h.fake.Calls())
		assert.Assert(t, h.keys <= 6, "J6 took %d keys", h.keys)
		total += h.keys
	})
	assert.Assert(t, total <= 20, "the six journeys took %d keys", total)
	t.Logf("journeys total: %d keys", total)
}

func TestConfirmIsArmedAfterADelay(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
	h.keysSeq("enter", "D", "y") // typed ahead: ignored
	assert.Equal(t, len(h.fake.Calls()), 0)
	h.mustContain("armed in 1s")
	h.keysSeq("v")
	h.mustContain("--volumes")
	h.send(armMsg{id: h.m.ov.cf.id})
	h.keysSeq("esc")
	assert.Equal(t, len(h.fake.Calls()), 0)
	_ = client.OpDown
}

func TestWatchCanBeToggledOffWhileItsBatchesAreInFlight(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
	h.keysSeq("enter", "W", "W", "W", "W")
	h.mustContain("stopped watching")
}

func TestLeavingTheProjectCancelsItsStreams(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
	h.key("enter")
	h.key("P") // goleak (TestMain) fails the package if the session's goroutines survive
	h.mustContain("Compose projects")
	h.keysSeq("enter", "P")
	h.mustContain("Compose projects")
}

func TestOpenPortFromThePicker(t *testing.T) {
	var opened []string
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, open: func(u string) error { opened = append(opened, u); return nil }})
	h.keysSeq("enter", "o", "5") // proxy publishes 80 and 443
	h.mustContain("opening http://localhost:80")
	assert.DeepEqual(t, opened, []string{"http://localhost:80"})
	assert.Equal(t, portURL(client.Port{Host: "0.0.0.0", Public: 443, Target: 443}), "https://localhost:443")
	assert.Equal(t, portURL(client.Port{Host: "::1", Public: 8080, Target: 80}), "http://[::1]:8080")
	h.keysSeq("o", "4") // mail publishes nothing
	h.mustContain("mail publishes no port")
}
