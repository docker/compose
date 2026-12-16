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
	"time"

	"gotest.tools/v3/assert"
)

// Iteration 20: the focus card has tabs and fills its height.

func TestTabsCycleAndPersistAcrossFocus(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.mustContain("Diagnosis")
	h.mustContain("Probable cause")
	h.key("]")
	h.mustContain("Latest logs") // Logs tab
	assert.Equal(t, h.m.ck.tab, 1)
	h.keysSeq("]", "]")
	h.mustContain("no sample") // Stats tab, before any sample: it says why
	h.advance(3 * time.Second)
	h.advance(3 * time.Second)
	h.mustContain("percent of one core")
	h.mustContain("Memory")
	h.mustContain("212M of 512M (41%)")
	h.key("right") // another service: the tab stays
	assert.Equal(t, h.m.ck.tab, 3)
	h.key("]")
	h.mustContain("image")
	h.mustContain("redis:7") // Config of the next service
	h.mustContain("compose.override.yaml")
	h.key("]")
	h.mustContain("container") // Inspect
	h.key("]")
	assert.Equal(t, h.m.ck.tab, 0)
	h.key("[")
	assert.Equal(t, h.m.ck.tab, 5)
}

func TestHealthTabListsEveryProbe(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.waitContain("curl -fsS")
	h.keysSeq("]", "]")
	h.mustContain("200 OK")
	h.mustContain("failing streak 3")
}

func TestDetailsOverlayHasTheTabsToo(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 100, h: 34, dark: true})
	h.keysSeq("enter", "enter")
	h.mustContain("details")
	h.mustContain("Diagnosis")
	h.key("]")
	assert.Equal(t, h.m.ck.tab, 1)
	h.mustContain("details") // still open
	h.key("esc")
	assert.Assert(t, h.m.ov.kind == ovNone)
}

// The diagnosis fills the card and every tab keeps its footer, at 200x50 and in
// the details overlay (the other tabs hold only as much as the service has).
func TestFocusCardHasNoEmptyTailAndKeepsItsFooter(t *testing.T) {
	for tab := range tabNames {
		h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
		h.key("enter")
		h.waitContain("curl -fsS")
		for range tab {
			h.key("]")
		}
		h.mustContain("next tab")
		blank := 0
		for _, line := range strings.Split(h.screen(), "\n") {
			i := strings.LastIndex(line, "│ │")
			if i < 0 {
				continue
			}
			if strings.TrimSpace(strings.Trim(line[i+len("│ │"):], "│")) == "" {
				blank++
			} else {
				blank = 0
			}
		}
		assert.Assert(t, blank <= 2 || tab != 0, "tab %s ends with %d blank rows:\n%s", tabNames[tab], blank, h.screen())
		h.key("enter") // the details overlay
		h.mustContain("next tab")
		h.key("esc")
	}
}
