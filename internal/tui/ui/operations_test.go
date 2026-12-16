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

// Iteration 11: building and pulling before `up`, and what a failure looks like.

func TestUpShowsBuildProgressThenTheFullFailure(t *testing.T) {
	f := stoppedShop()
	f.FailRun(client.OpUp,
		errors.New("failed to solve: web: process \"/bin/sh -c npm ci\" did not complete successfully: exit code: 1\nport is already allocated: 0.0.0.0:80"),
		client.OpUpdate{Resource: "build", Text: "#7 [web 4/9] RUN npm ci", Status: "working"},
	)
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: f})
	h.keysSeq("enter", "U", "enter")
	h.waitContain("failed to solve")             // the activity line says what failed...
	h.mustContain("✗ port is already allocated") // ...and the canvas keeps the whole error
	h.mustContain("! why")
	// still usable: the stack can be tried again
	h.keysSeq("U", "enter")
	assert.Equal(t, len(h.fake.Calls()), 2)
}

func TestBuildStepsFillTheProgressBar(t *testing.T) {
	var a activity
	a.progress(client.OpUpdate{Resource: "build", Text: "#9 [web build 6/9] RUN npm run build", Status: "working"})
	assert.Equal(t, a.pct, 66)
	a.progress(client.OpUpdate{Resource: "Image web", Text: "Pulling", Status: "working"})
	assert.Equal(t, a.pct, 0) // pull progress counts resources done, not build steps
}

// Iteration 12: a compose file that cannot be loaded.

func invalidHere() *fake.Fake {
	f := fake.Shop()
	f.SetHereInvalid("broken", "/home/lea/src/broken", "yaml: line 7: mapping values are not allowed in this context")
	return f
}

func TestInvalidComposeFileKeepsTheProjectListUsable(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: invalidHere()})
	h.mustContain("broken")
	h.mustContain("invalid file")
	h.mustContain("mapping values")
	h.mustContain("shop") // the other projects are still listed
	h.key("enter")
	h.mustContain("compose file invalid")
	h.mustContain("Fix the file")
	h.key("U")
	h.mustContain("the compose file is invalid")
	assert.Equal(t, len(h.fake.Calls()), 0)
}

func TestFileBrokenWhileOpenKeepsTheLastGoodModel(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.key("enter")
	snap := h.fake.Snapshots("shop")
	snap.LoadErr = "compose.yaml: services.api.image must be a string"
	h.fake.SetSnapshot(snap)
	h.advance(6 * time.Second)
	h.waitContain("compose file invalid")
	h.mustContain("keeping the last good version")
	h.mustContain("1✗api") // the stack is still shown
	h.key("r")             // restart works from the containers
	h.mustContain("restart › which service?")
}

func TestFixingTheFileClearsTheBanner(t *testing.T) {
	f := invalidHere()
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: f})
	h.key("enter")
	h.mustContain("compose file invalid")
	fixed := client.Ref{Name: "broken", WorkingDir: "/home/lea/src/broken", ConfigFiles: []string{"/home/lea/src/broken/compose.yaml"}}
	f.SetSnapshot(client.Snapshot{Ref: fixed, Loaded: true, Services: []client.Service{{Name: "web", Desired: 1}}})
	h.advance(6 * time.Second)
	h.waitContain("1 web")
	assert.Assert(t, !h.contains("compose file invalid"), h.screen())
	assert.Equal(t, h.m.ck.ref.Problem, "")
}

// Iteration 13: active and inactive projects and services; stop and start.

func stoppedStack() *fake.Fake {
	f := fake.Shop()
	snap := f.Snapshots("shop")
	for i := range snap.Services {
		cs := make([]client.Container, len(snap.Services[i].Containers))
		copy(cs, snap.Services[i].Containers)
		for j := range cs {
			cs[j].State = client.StateExited
		}
		snap.Services[i].Containers = cs
	}
	f.SetSnapshot(snap)
	return f
}

func TestStoppedStackSaysWhatToPress(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedStack()})
	h.key("enter")
	h.mustContain("the stack is stopped")
	h.mustContain("S start")
	h.keysSeq("S", "*") // start every service
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose start"})
	h.waitFor("the operation to finish", func() bool { return !h.m.ck.opRunning() })
	h.advance(time.Second)
	h.waitFor("a running stack", func() bool { return !h.contains("the stack is stopped") })
}

func TestStopOneService(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "s", "4") // mail
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose stop mail"})
	h.waitFor("the operation to finish", func() bool { return !h.m.ck.opRunning() })
	h.advance(time.Second)
	h.waitContain("mail stopped")
	h.mustContain("S start them")
}

// Iteration 14: repeated `up` shows what the converge did.
func TestOutcomeSummaryOfARepeatedUp(t *testing.T) {
	var a activity
	for _, u := range []client.OpUpdate{
		{Resource: "Container shop-api-1", Text: "Recreated", Status: "done"},
		{Resource: "Container shop-db-1", Text: "Running", Status: "done"},
		{Resource: "Container shop-cache-1", Text: "Running", Status: "done"},
		{Resource: "Container shop-web-1", Text: "Started", Status: "done"},
		{Resource: "Network shop_default", Text: "Created", Status: "done"}, // not a container
	} {
		a.progress(u)
	}
	a.at = fake.Clock
	assert.Equal(t, doneText(a, fake.Clock.Add(3*time.Second)), "recreated 1 · started 1 · unchanged 2 · 3s")
}

// Iteration 15: the compose file is edited while the TUI is open.
func TestEditedComposeFileIsFlaggedUntilUpApplies(t *testing.T) {
	f := fake.Shop()
	snap := f.Snapshots("shop")
	snap.ConfigModTime = fake.Clock.Add(-time.Minute) // containers were created 10 minutes ago
	f.SetSnapshot(snap)
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: f})
	h.key("enter")
	h.mustContain("compose.yaml changed since the containers were created")
	h.keysSeq("U", "enter")
	h.waitFor("the operation to finish", func() bool { return !h.m.ck.opRunning() })
	assert.Assert(t, !h.contains("changed since the containers were created"), h.screen())
}

func TestNewServiceInTheEditedFileAppears(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
	h.key("enter")
	snap := h.fake.Snapshots("shop")
	snap.Services = append(snap.Services, client.Service{Name: "zipkin", Image: "openzipkin/zipkin", Desired: 1})
	h.fake.SetSnapshot(snap)
	h.advance(6 * time.Second)
	h.waitContain("zipkin")
	h.mustContain("9·zipkin")
}

// Iteration 16: jobs and run-to-completion services.

func withJobs() *fake.Fake {
	f := fake.Shop()
	f.AddJobs("shop", "migrate", "seed")
	f.SetJobResult("migrate", 0, "applied 12 migrations")
	f.SetJobResult("seed", 2, "ERROR seed: duplicate key value", "rolled back")
	return f
}

func TestDeclaredJobsAreRunWithRAndReportTheirExit(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: withJobs()})
	h.key("enter")
	h.mustContain("job · manual") // never run
	h.keysSeq("right", "right", "right", "right", "right", "right", "right", "right")
	h.mustContain("run job") // the footer says what r does on a job
	h.keysSeq("r", "9")      // migrate
	h.waitFor("the job to end", func() bool { return !h.m.ck.opRunning() })
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose run --rm migrate"})
	h.mustContain("applied 12 migrations") // its output reached the log canvas
	h.mustContain("exit 0 after")
	h.advance(time.Second)
	h.waitContain("job done · 3s")
}

func TestAFailedJobIsAProblemWithItsOutput(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: withJobs()})
	h.key("enter")
	h.keysSeq("r", "s", "e", "e", "d", "enter") // filter "seed"
	h.waitFor("the job to end", func() bool { return !h.m.ck.opRunning() })
	h.mustContain("exited with code 2")
	h.mustContain("duplicate key value")
	h.advance(time.Second)
	h.waitContain("job exit 2")
	h.mustContain("problem 1 of 2")
}

func TestOneShotServiceThatCompletedIsDoneNotStopped(t *testing.T) {
	f := fake.Shop()
	snap := f.Snapshots("shop")
	snap.Services = append(snap.Services, client.Service{
		Name: "init", OneShot: true,
		Containers: []client.Container{{Name: "shop-init-1", State: client.StateExited, ExitCode: 0, Status: "Exited (0) 3 minutes ago"}},
	})
	f.SetSnapshot(snap)
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, fake: f})
	h.key("enter")
	h.mustContain("done · exit 0")
	assert.Assert(t, !h.contains("init stopped"), h.screen())
}

// Iteration 17: orphans, profiles, one-off containers.
func TestOrphansProfilesAndOneOffs(t *testing.T) {
	f := fake.Shop()
	snap := f.Snapshots("shop")
	snap.OneOffs = 2
	snap.Services = append(snap.Services,
		client.Service{Name: "legacy", Orphan: true, Containers: []client.Container{{Name: "shop-legacy-1", State: client.StateRunning}}},
		client.Service{Name: "debug", Disabled: true, Profiles: []string{"debug"}},
	)
	f.SetSnapshot(snap)
	h := newHarness(t, harnessOpts{w: 260, h: 50, dark: true, fake: f})
	h.key("enter")
	h.mustContain("orphan running")
	h.mustContain("legacy no longer in the compose file")
	h.mustContain("profile debug")
	h.mustContain("2 one-off")
	assert.Equal(t, countsOf(h.m.ck.snap).total, 9)  // the profile service is neither up nor down
	h.keysSeq("r", "d", "e", "b", "u", "g", "enter") // digits stop at 9: the 11th service is reached by its name
	h.mustContain("its profile (debug) is not enabled")
	assert.Equal(t, len(h.fake.Calls()), 0)
}
