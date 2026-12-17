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
	"testing"

	"gotest.tools/v3/assert"
)

// Tab walks the sections of the project screen, the arrows move inside the one
// that has the focus.

func TestTabWalksServicesLogsAndDetailsAndLoops(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	assert.Equal(t, h.m.ck.pane, paneServices)
	h.key("tab")
	assert.Equal(t, h.m.ck.pane, paneLogs)
	h.key("tab")
	assert.Equal(t, h.m.ck.pane, paneDetails)
	h.key("tab")
	assert.Equal(t, h.m.ck.pane, paneServices, "it loops")
	h.key("shift+tab")
	assert.Equal(t, h.m.ck.pane, paneDetails, "and shift+tab goes the other way")
	h.key("shift+tab")
	assert.Equal(t, h.m.ck.pane, paneLogs)
}

func TestArrowsActInTheSectionThatHasTheFocus(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.key("right") // services: another service
	assert.Equal(t, h.m.ck.focus, 1)
	assert.Equal(t, h.m.ck.tab, 0)
	h.key("left")
	assert.Equal(t, h.m.ck.focus, 0)

	h.key("tab") // logs: the arrows do nothing
	h.keysSeq("right", "left")
	assert.Equal(t, h.m.ck.focus, 0)
	assert.Equal(t, h.m.ck.tab, 0)

	h.key("tab") // details: another tab, the service stays
	h.key("right")
	assert.Equal(t, h.m.ck.tab, 1)
	assert.Equal(t, h.m.ck.focus, 0)
	h.key("left")
	h.key("left")
	assert.Equal(t, h.m.ck.tab, len(tabNames)-1, "the tabs loop too")
}

func TestWithoutRoomForTheDetailsTabOnlyWalksServicesAndLogs(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 100, h: 34, dark: true})
	h.key("enter")
	h.key("tab")
	assert.Equal(t, h.m.ck.pane, paneLogs)
	h.key("tab")
	assert.Equal(t, h.m.ck.pane, paneServices)
	h.key("right")
	assert.Equal(t, h.m.ck.focus, 1)
}

func TestTheDetailsPaneIsLeftWhenTheTerminalShrinks(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.keysSeq("enter", "tab", "tab")
	assert.Equal(t, h.m.ck.pane, paneDetails)
	h.send(windowSize(100, 34))
	h.key("right") // the details are gone: the arrow moves the service
	assert.Equal(t, h.m.ck.focus, 1)
	assert.Equal(t, h.m.ck.tab, 0)
}

func TestTheDetailsPopupKeepsItsTabsOnTheArrows(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 100, h: 34, dark: true})
	h.keysSeq("enter", "enter")
	assert.Equal(t, h.m.ov.kind, ovCard)
	h.key("right")
	assert.Equal(t, h.m.ov.kind, ovCard)
	assert.Equal(t, h.m.ck.tab, 1)
	h.key("tab")
	assert.Equal(t, h.m.ck.tab, 2)
	h.key("left")
	assert.Equal(t, h.m.ck.tab, 1)
}

func TestEnterOpensTheDetailsOnlyWhenTheyAreNotOnScreen(t *testing.T) {
	wide := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	wide.key("enter")
	assert.Assert(t, !hasHint(wide.m.ck.hints(wide.m.detailsInline()), "enter"), "no keycap for it")
	wide.key("enter")
	assert.Equal(t, wide.m.ov.kind, ovNone, "nothing to open: they are already beside the logs")

	narrow := newHarness(t, harnessOpts{w: 100, h: 34, dark: true})
	narrow.key("enter")
	assert.Assert(t, hasHint(narrow.m.ck.hints(narrow.m.detailsInline()), "enter"))
	narrow.key("enter")
	assert.Equal(t, narrow.m.ov.kind, ovCard)
}

func hasHint(hs []keyHint, key string) bool {
	return slices.ContainsFunc(hs, func(h keyHint) bool { return h.key == key })
}
