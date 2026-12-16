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
	"regexp"
	"testing"

	"gotest.tools/v3/assert"
)

// The automated half of the hallway test (docs/tui/HALLWAY.md): a first-time
// user who has read nothing. Each task is done by pressing the key the
// screen itself prints next to the word for what the user wants ("restart",
// "diagnose", "build…"). If the hint is not on screen when it is needed, or
// the key it shows does not do what it says, the test fails with the screen.

// pressHint finds "<key> <label>" on the screen and presses that key.
func (h *harness) pressHint(label string) {
	h.t.Helper()
	re := regexp.MustCompile(`(?m)(\S+)\s{1,3}` + regexp.QuoteMeta(label) + `(?:\s|$)`)
	m := re.FindStringSubmatch(h.screen())
	if m == nil {
		h.t.Fatalf("no hint %q on the screen a first-time user sees:\n%s", label, h.screen())
	}
	key := m[1]
	h.t.Logf("task step: %q → press %s", label, key)
	h.key(key)
}

func TestFirstTimeUserTasks(t *testing.T) {
	t.Run("start a project that is not running", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
		h.pressHint("open") // the project list says what enter does
		h.pressHint("up…")
		h.mustContain("$ docker compose up -d") // the dialog opens on the plain command
		h.pressHint("run")
		assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d"})
	})
	t.Run("build every service", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
		h.pressHint("open")
		h.pressHint("build…")
		h.mustContain("target all 8 services") // the dialog says what enter will do
		h.pressHint("run")
		assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --build"})
	})
	t.Run("find out why a service is failing", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
		h.pressHint("open")
		h.pressHint("diagnose")
		h.mustContain("Why is api unhealthy?")
		h.mustContain("blocking")
	})
	t.Run("restart a service", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
		h.pressHint("open")
		h.pressHint("restart")
		h.mustContain("which service?")
		h.pressHint("pick")
		assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose restart api"})
	})
	t.Run("read the logs of one service", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
		h.pressHint("open")
		h.mustContain("1-9") // the footer says the digits pick a service
		h.pressHint("solo")  // the footer shows "1-9 solo"; the focus card shows "l solo logs"
		h.mustContain("logs · api")
	})
	t.Run("find an action by name", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
		h.pressHint("open")
		h.pressHint("palette")
		h.typeText("down")
		h.key("enter")
		h.mustContain("Stop and remove the shop project?")
	})
	t.Run("ask for help, then leave", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
		h.pressHint("help")
		h.mustContain("Keys")
		h.key("esc")
		h.pressHint("quit")
	})
}
