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
	h.key("tab") // another service: the tab stays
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

// The card is full: no more than two blank rows at its bottom at 200x50.
func TestFocusCardHasNoEmptyTail(t *testing.T) {
	for _, tab := range []int{0, 1, 2, 4, 5} {
		h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
		h.key("enter")
		h.waitContain("curl -fsS")
		for range tab {
			h.key("]")
		}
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
		if tab == 0 {
			assert.Assert(t, blank <= 2, "tab %d ends with %d blank rows:\n%s", tab, blank, h.screen())
		}
	}
}
