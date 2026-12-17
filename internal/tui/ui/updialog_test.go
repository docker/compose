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
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The up…/build… dialog: all services or a marked set, build / no build,
// pull policy — and the exact command it runs, from the launchpad and from
// a running stack.

func TestBuildAllFromTheLaunchpad(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "b")
	h.mustContain("build › which services?")
	h.mustContain("target all 8 services") // nothing marked on a stack that does not exist yet: every service
	h.mustContain("$ docker compose up -d --build")
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --build"})
	assert.Assert(t, h.keys <= 3, "build everything took %d keys", h.keys) // open the project, b, enter
}

func TestBuildAMarkedSetFromTheLaunchpad(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "b", "space", "down", "down", "space")
	h.mustContain("target 2 of 8 marked")
	h.mustContain("$ docker compose up -d --build api db")
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --build api db"})
}

func TestDialogSelectAllNoneAndDigits(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u", "a")
	h.mustContain("target all 8 services")
	h.key("n")
	h.keysSeq("2", "3")
	h.mustContain("target 2 of 8 marked")
	h.mustContain("$ docker compose up -d cache db")
	h.key("a") // marks the rest
	h.key("a") // all marked: clears
	h.mustContain("target all 8 services")
	h.key("esc")
	assert.Equal(t, len(h.fake.Calls()), 0)
}

func TestUpDialogPolicies(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u")
	h.mustContain("up › which services?")
	h.mustContain("$ docker compose up -d")
	h.key("p")
	h.mustContain("$ docker compose up -d --pull always")
	h.keysSeq("b") // missing images only -> always
	h.mustContain("$ docker compose up -d --build --pull always")
	h.key("b") // -> never
	h.mustContain("$ docker compose up -d --no-build --pull always")
	h.keysSeq("p", "p", "p") // missing, never, policy
	assert.Assert(t, !strings.Contains(h.screen(), "--pull"))
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --no-build"})
}

func TestBuildOnARunningStackStillTargetsTheFocusedService(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "b")
	h.mustContain("$ docker compose up -d --build api")
	h.mustContain("under the cursor")
	h.key("a") // the whole stack
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --build"})
}

func TestBuildFromTheDiagnosisCardRebuildsTheService(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "!", "b")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --build api"})
}

func TestPullFailureSaysWhatToDo(t *testing.T) {
	f := stoppedShop()
	f.FailRun(client.OpUp, errors.New("pull access denied for agents-demo, repository does not exist or may require authorization"))
	h := newHarness(t, harnessOpts{w: 140, h: 40, dark: true, fake: f})
	h.keysSeq("enter", "U", "enter")
	h.waitContain("pull access denied")
	h.mustContain("agents-demo cannot be pulled")
	h.mustContain("Built by this project")
	h.mustContain("docker login")
	// the launchpad stays: the options are one key away
	h.key("u")
	h.mustContain("up › which services?")
}

func TestPullFailureHints(t *testing.T) {
	assert.Equal(t, len(pullFailureHints("port is already allocated")), 0)
	assert.Equal(t, len(pullFailureHints("manifest for x:1 not found: manifest unknown")), 3)
	h := pullFailureHints(`Error response from daemon: failed to resolve reference "registry.invalid/gemma:1": no such host`)
	assert.Equal(t, len(h), 3)
	assert.Assert(t, strings.HasPrefix(h[0], "registry.invalid/gemma:1 cannot be pulled"), h[0])
}

func TestBuildDialogNeverFallsBackToAnImplicitBuild(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "b")
	for i := 0; i < 5; i++ { // always, never, always, … : each label says what the command does
		h.key("b")
		want := "--build"
		if i%2 == 0 {
			want = "--no-build"
		}
		h.mustContain("$ docker compose up -d " + want)
		assert.Assert(t, !strings.Contains(h.screen(), "missing images only"))
	}
}

func TestDialogOffersOnlyWhatUpCanStart(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	snap := h.fake.Snapshots("shop")
	snap.Services[3].Disabled, snap.Services[3].Profiles = true, []string{"debug"} // mail
	snap.Services[4].Job = true                                                    // proxy
	h.fake.SetSnapshot(snap)
	h.keysSeq("enter", "b")
	h.advance(6 * time.Second) // the snapshot is read again
	h.key("esc")
	h.key("b")
	h.mustContain("target all 6 services")
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --build"})
}

func TestFilterThatMatchesNothingRunsNothing(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "b", "/", "z", "z")
	h.mustContain("no service matches")
	h.keysSeq("enter", "enter") // keeps the filter, then tries to run
	assert.Equal(t, len(h.fake.Calls()), 0)
	h.mustContain("nothing to run")
	h.keysSeq("backspace") // not in filter mode any more: nothing happens
	h.keysSeq("/", "backspace", "backspace", "d", "b")
	h.keysSeq("enter", "enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --build db"})
}

func TestDigitsAreIgnoredWhileFiltered(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u", "/", "d", "b", "enter", "1")
	assert.Equal(t, len(h.m.ov.up.marks), 0)
}

func TestTheWholeCommandIsShownEvenWithManyMarks(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u", "p", "p", "p", "p") // pull never
	h.keysSeq("1", "2", "3", "4", "5", "6", "7")
	s := h.screen()
	assert.Assert(t, strings.Contains(s, "queue web"), s) // the whole command, wrapped, not cut
	h.key("enter")
	acts := h.fake.Actions()
	assert.Equal(t, len(acts), 1)
	assert.DeepEqual(t, acts[0].Services, []string{"api", "cache", "db", "mail", "proxy", "queue", "web"})
	assert.Equal(t, acts[0].Pull, client.PullDefault)
}

func TestActionsCarryTheirPolicies(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u", "p", "b", "b", "enter") // pull always, build never
	acts := h.fake.Actions()
	assert.Equal(t, len(acts), 1)
	assert.Equal(t, acts[0].Pull, client.PullAlways)
	assert.Equal(t, acts[0].Build, client.BuildNever)
	assert.Equal(t, len(acts[0].Services), 0)
}

func TestPullHintsFitTheNarrowLaunchpad(t *testing.T) {
	f := stoppedShop()
	f.FailRun(client.OpUp, errors.New("pull access denied for agents-demo, repository does not exist"))
	h := newHarness(t, harnessOpts{w: 80, h: 30, dark: true, fake: f})
	h.keysSeq("enter", "U", "enter")
	h.waitContain("pull access denied")
	for _, line := range strings.Split(h.screen(), "\n") {
		assert.Assert(t, !strings.Contains(line, "…") || !strings.Contains(line, "→"), line)
	}
	h.mustContain("pull policy")
}

func TestABuildFailureDoesNotSuggestPulling(t *testing.T) {
	assert.Equal(t, len(pullFailureHints(`failed to solve: busybox:nope: failed to resolve source metadata: not found`)), 0)
}

// The up dialog: what the human asked for, "the same popup as scope or down",
// opening on the plain command, from every place U is.
func TestUpOpensOnThePlainCommandAndRunsIt(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "U")
	h.mustContain("up › which services?")
	h.mustContain("$ docker compose up -d")
	h.mustContain("target all 8 services")
	assert.Assert(t, !strings.Contains(h.screen(), "--build"))
	assert.Equal(t, len(h.fake.Calls()), 0, "U opens the dialog, it does not run")
	h.key("enter")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d"})
}

func TestUpDialogOptions(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "U", "space", "down", "space", "b", "p", "r")
	h.mustContain("$ docker compose up -d --build --pull always --force-recreate api cache")
	h.key("enter")
	acts := h.fake.Actions()
	assert.Equal(t, len(acts), 1)
	assert.Equal(t, acts[0].Kind, client.OpRecreate)
	assert.DeepEqual(t, acts[0].Services, []string{"api", "cache"})
	assert.Equal(t, acts[0].Build, client.BuildAlways)
	assert.Equal(t, acts[0].Pull, client.PullAlways)
}

func TestUpDialogOptionsTheSDKDoesNotTakeRunTheClassicCommand(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "U", "d", "o", "w")
	h.mustContain("$ docker compose up -d --no-deps --remove-orphans --wait")
	h.key("enter")
	h.waitContain("exit 0")
	assert.DeepEqual(t, h.fake.OutputCalls(), []string{"docker compose up -d --no-deps --remove-orphans --wait"})
	assert.Equal(t, len(h.fake.Calls()), 0)
}

func TestUpDialogIsReachableFromTheLaunchpadTheCockpitTheDetailsAndTheDiagnosis(t *testing.T) {
	for name, keys := range map[string][]string{
		"launchpad": {"enter", "U"},
		"u alias":   {"enter", "u"},
		"details":   {"enter", "enter", "U"},
		"diagnosis": {"enter", "!", "U"},
	} {
		f := stoppedShop()
		if name == "details" || name == "diagnosis" {
			f = nil
		}
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: f})
		h.keysSeq(keys...)
		assert.Assert(t, h.m.ov.kind == ovUp, name)
		h.mustContain("$ docker compose up -d")
	}
	// and by mouse: the keycap in the footer
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.key("enter")
	h.click("up…")
	assert.Assert(t, h.m.ov.kind == ovUp)
	h.click("recreate") // an option box
	h.mustContain("$ docker compose up -d --force-recreate")
	h.click("run")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --force-recreate"})
}

func TestUpDialogFFormKeepsTheOptions(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "U", "r", "d", "f")
	h.mustContain("$ docker compose up -d --force-recreate --no-deps")
}
