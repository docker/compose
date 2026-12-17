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
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
	"github.com/docker/compose/v5/internal/tui/logbuf"
)

// Iteration 21: ctrl+p palette and the wrap toggle.

func TestPaletteRunsRestartOfAPI(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.mustContain("Command palette")
	h.typeText("rst api")
	h.mustContain("docker compose restart api") // the command it stands for, before running it
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose restart api"})
}

func TestPaletteKeepsTheGuards(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("kill queue")
	h.key("enter")
	h.mustContain("Kill queue?") // the confirmation, as with ctrl+k
	assert.Equal(t, len(h.fake.Calls()), 0)

	ro := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, readOnly: true})
	ro.keysSeq("enter", "ctrl+p")
	ro.typeText("restart api")
	ro.key("enter")
	ro.mustContain("read-only")
	assert.Equal(t, len(ro.fake.Calls()), 0)
}

func TestPaletteNavigationAndKeys(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("focus db")
	h.key("enter")
	assert.Equal(t, h.m.ck.snap.Services[h.m.ck.focus].Name, "db")
	h.key("ctrl+p")
	h.typeText("wrap")
	h.key("enter")
	assert.Assert(t, h.m.ck.wrap)
	h.key("ctrl+p")
	h.typeText("zzz")
	h.mustContain("nothing matches")
	h.key("esc")
	assert.Assert(t, h.m.ov.kind == ovNone)
}

func TestPaletteOnTheProjectList(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.key("ctrl+p")
	h.typeText("open blog")
	h.key("enter")
	h.mustContain("blog")
	assert.Assert(t, h.m.screen == scrCockpit)
}

func TestFuzzyPrefersWordStartsAndRuns(t *testing.T) {
	a, ok := fuzzy("restart api", "rest")
	assert.Assert(t, ok)
	b, ok := fuzzy("kill the reserve stuff", "rest")
	assert.Assert(t, ok)
	assert.Assert(t, a > b)
	_, ok = fuzzy("down", "dx")
	assert.Assert(t, !ok)
}

func TestWrapShowsTheWholeLongLine(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
	h.key("enter")
	h.waitFor("the log tail", func() bool { return h.m.ck.buf.Len() >= 23 }) // the stream is asynchronous
	long := "ERROR amqp: dial tcp queue:5672: connect: connection refused (retry 1/∞ in 2s) and then some more words to be sure it is long"
	assert.Assert(t, !strings.Contains(h.screen(), "some more words")) // cut on one row
	h.m.ck.buf.Add(logbuf.Line{Time: fake.Clock, Service: "api", Replica: "shop-api-1", Text: long})
	h.keysSeq("w")
	h.mustContain("WRAP")
	h.mustContain("some more words")
	h.mustContain("↳")
	h.key("w")
	assert.Assert(t, !strings.Contains(h.screen(), "some more words"))
}

var _ = client.StateHealthy

// typeText types s key by key.
func (h *harness) typeText(s string) {
	h.t.Helper()
	for _, c := range s {
		if c == ' ' {
			h.key("space")
			continue
		}
		h.key(string(c))
	}
}
