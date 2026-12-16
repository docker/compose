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

	"github.com/charmbracelet/x/ansi"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

func header(h *harness) string { return strings.Split(h.screen(), "\n")[0] }

// The version of Compose is in the header of every screen, next to the engine,
// and gives way before the engine and the clock do.
func TestTheComposeVersionIsInTheHeaders(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {100, 30}, {120, 40}, {200, 50}} {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true})
		list := header(h)
		h.key("enter")
		cockpit := header(h)
		for what, line := range map[string]string{"project list": list, "cockpit": cockpit} {
			assert.Assert(t, ansi.StringWidth(line) <= sz[0], "%dx%d %s header is %d wide: %q", sz[0], sz[1], what, ansi.StringWidth(line), line)
			assert.Assert(t, strings.Contains(line, "engine"), "%dx%d %s: the engine always shows: %q", sz[0], sz[1], what, line)
			assert.Assert(t, strings.Contains(line, ":"), "%dx%d %s: so does the clock: %q", sz[0], sz[1], what, line)
			if sz[0] >= 100 {
				assert.Assert(t, strings.Contains(line, "compose v2.40.3"), "%dx%d %s: %q", sz[0], sz[1], what, line)
			}
		}
	}
}

func TestTheVersionIsDroppedBeforeTheEngineOrTheClockWhenTheHeaderIsFull(t *testing.T) {
	f := stoppedShop()
	f.EnvInfo.ComposeVersion = "dev 0123456789ab+ with a very long suffix that does not fit anywhere"
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true, fake: f})
	h.key("enter")
	line := header(h)
	assert.Assert(t, ansi.StringWidth(line) <= 80, line)
	assert.Assert(t, strings.Contains(line, "engine") && strings.Contains(line, ":"), line)
}

// A long version (a vendor build, a pre-release) takes room from nothing but itself.
func TestALongVersionNeverCostsTheLogoTheEngineOrTheClock(t *testing.T) {
	for _, v := range []string{"v2.40.3-desktop.1+build.1234", "dev 0123456789ab+ with a very long suffix that does not fit anywhere at all", strings.Repeat("v", 80)} {
		for _, sz := range [][2]int{{80, 24}, {100, 30}, {110, 30}, {120, 40}, {140, 40}, {200, 50}} {
			f := stoppedShop()
			f.EnvInfo.ComposeVersion = v
			h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true, fake: f})
			list := header(h)
			h.key("enter")
			for what, line := range map[string]string{"project list": list, "cockpit": header(h)} {
				assert.Assert(t, ansi.StringWidth(line) <= sz[0], "%dx%d %s: %q", sz[0], sz[1], what, line)
				assert.Assert(t, strings.Contains(line, "◆ compose"), "%dx%d %s lost its logo (%q): %q", sz[0], sz[1], what, v, line)
				assert.Assert(t, strings.Contains(line, "engine") && strings.Contains(line, ":"), "%dx%d %s lost the engine or the clock (%q): %q", sz[0], sz[1], what, v, line)
			}
		}
	}
}

func TestADevelopmentBuildAndAnUnknownVersionAreShownGracefully(t *testing.T) {
	for _, v := range []string{"dev", "dev 3f2a1c9+", "1da84f7.m"} {
		f := stoppedShop()
		f.EnvInfo.ComposeVersion = v
		h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: f})
		assert.Assert(t, strings.Contains(header(h), "compose "+v), "%q: %s", v, header(h))
	}
	f := stoppedShop()
	f.EnvInfo.ComposeVersion = ""
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: f})
	assert.Assert(t, !strings.Contains(header(h), "│  compose"), header(h)) // nothing is said when nothing is known
	h.keysSeq("enter", "?")
	h.mustContain("unknown version")
}

func TestTheHelpSaysWhichComposeAndWhichEngine(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
	h.keysSeq("enter", "?")
	h.mustContain("About  compose v2.40.3")
	h.mustContain("engine 29.1.2")
}

func TestTheEnginesVersionIsLearnedFromTheFirstPing(t *testing.T) {
	f := stoppedShop()
	f.EnvInfo.ServerVersion = ""
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: f})
	assert.Assert(t, !strings.Contains(header(h), "engine 29"), header(h))
	f.EnvInfo.ServerVersion = "29.1.2" // the engine answered
	h.send(pingMsg{})
	h.settle()
	assert.Assert(t, strings.Contains(header(h), "engine 29.1.2"), header(h))
}

func TestAHostileVersionStringCannotTouchTheScreen(t *testing.T) {
	f := stoppedShop()
	f.EnvInfo = client.Env{Context: hostile + "c", Host: "h", ServerVersion: hostile + "1", ComposeVersion: hostile + "v9"}
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: f})
	onlyTextAndColours(t, "header", h.m.View().Content)
	h.keysSeq("enter", "?")
	onlyTextAndColours(t, "help", h.m.View().Content)
}
