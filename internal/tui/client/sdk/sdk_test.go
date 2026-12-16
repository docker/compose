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

package sdk

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/pkg/api"
)

func TestParseStatus(t *testing.T) {
	running, stopped := parseStatus("running(3), exited(1), paused(2)")
	assert.Equal(t, running, 3)
	assert.Equal(t, stopped, 3)
	running, stopped = parseStatus("")
	assert.Equal(t, running+stopped, 0)
}

func TestServiceOfAndTimestamps(t *testing.T) {
	assert.Equal(t, serviceOf("api-1"), "api")
	assert.Equal(t, serviceOf("my-api-12"), "my-api")
	assert.Equal(t, serviceOf("proxy"), "proxy")
	ts, text := splitTimestamp("2026-12-14T14:06:22.123456789Z hello world")
	assert.Equal(t, text, "hello world")
	assert.Equal(t, ts.UTC().Format(time.RFC3339Nano), "2026-12-14T14:06:22.123456789Z")
	_, text = splitTimestamp("no timestamp here")
	assert.Equal(t, text, "no timestamp here")
}

func TestStateOf(t *testing.T) {
	cases := []struct {
		s    container.ContainerState
		h    container.HealthStatus
		exit int
		want client.State
	}{
		{container.StateRunning, container.Healthy, 0, client.StateHealthy},
		{container.StateRunning, container.Unhealthy, 0, client.StateUnhealthy},
		{container.StateRunning, container.Starting, 0, client.StateStarting},
		{container.StateRunning, "", 0, client.StateRunning},
		{container.StateExited, "", 0, client.StateExited},
		{container.StateExited, "", 137, client.StateFailed},
		{container.StateExited, "", 143, client.StateExited}, // SIGTERM: a clean stop
		{container.StateRestarting, "", 0, client.StateRestarting},
		{container.StatePaused, "", 0, client.StatePaused},
	}
	for _, tc := range cases {
		assert.Equal(t, stateOf(api.ContainerSummary{State: tc.s, Health: tc.h, ExitCode: tc.exit}), tc.want, "%s/%s/%d", tc.s, tc.h, tc.exit)
	}
}

// The SDK calls the log consumer from one goroutine per container.
func TestLogStateIsSafeForConcurrentContainers(t *testing.T) {
	st := &logState{last: map[string]time.Time{}}
	base := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for _, name := range []string{"a-1", "b-1", "c-1"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				st.seen(name, base.Add(time.Duration(i)*time.Millisecond))
			}
		}()
	}
	wg.Wait()
	assert.Assert(t, st.seen("a-1", base), "an older line of a container is a repeat")
	assert.Assert(t, !st.seen("a-1", base.Add(time.Hour)))
	// a re-armed stream resumes from the slowest container: nothing is lost
	st.last["b-1"] = base
	assert.Equal(t, st.resume(), base)
}

func TestRunJobStreamsOutputAndReportsTheExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell stub")
	}
	dir := t.TempDir()
	stub := "#!/bin/sh\necho \"args: $*\"\necho oops >&2\nexit 3\n"
	assert.NilError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	c := &Client{runs: map[string]*client.JobRun{}}
	var lines []string
	code, err := c.RunJob(t.Context(), client.Ref{Name: "shop", WorkingDir: dir, ConfigFiles: []string{"/x/compose.yaml"}}, "migrate", func(l client.LogLine) { lines = append(lines, l.Text) })
	assert.NilError(t, err)
	assert.Equal(t, code, 3)
	assert.DeepEqual(t, lines, []string{"args: compose -f /x/compose.yaml --project-directory " + dir + " -p shop run --rm -T migrate", "oops"})
	run := c.runs["shop/migrate"]
	assert.Assert(t, !run.Running && run.ExitCode == 3)
	// the last run is what the snapshot reports for the job
	svcs := c.jobServices("shop", &types.Project{Jobs: types.Jobs{"migrate": {}, "seed": {}}})
	assert.Equal(t, len(svcs), 2)
	assert.Equal(t, svcs[0].Name, "migrate")
	assert.Equal(t, svcs[0].State(), client.StateFailed)
	assert.Equal(t, svcs[1].State(), client.StateNotCreated)
	assert.Equal(t, svcs[1].Schedule, "manual")
}

func TestMarkOneShots(t *testing.T) {
	svcs := []client.Service{
		{Name: "init"},
		{Name: "api", DependsOn: []client.Dependency{{Service: "init", Condition: "service_completed_successfully"}, {Service: "db", Condition: "service_healthy"}}},
		{Name: "db"},
	}
	markOneShots(svcs)
	assert.Assert(t, svcs[0].OneShot && !svcs[1].OneShot && !svcs[2].OneShot)
}

func TestWithPoliciesDoesNotTouchTheCachedModel(t *testing.T) {
	web := types.ServiceConfig{Name: "web"}
	web.Build = &types.BuildConfig{Context: "."}
	db := types.ServiceConfig{Name: "db"}
	db.Image = "postgres"
	model := &types.Project{Services: types.Services{"web": web, "db": db}}

	forced := withPolicies(model, client.Action{Kind: client.OpUp, Build: client.BuildAlways})
	assert.Equal(t, forced.Services["web"].PullPolicy, types.PullPolicyBuild)
	assert.Equal(t, forced.Services["db"].PullPolicy, "")
	assert.Equal(t, model.Services["web"].PullPolicy, "") // the shared model is unchanged

	// the rebuild operation is an up --build
	assert.Equal(t, withPolicies(model, client.Action{Kind: client.OpBuild}).Services["web"].PullPolicy, types.PullPolicyBuild)

	// --pull always applies to every service; --build still wins on the ones that build
	both := withPolicies(model, client.Action{Kind: client.OpUp, Build: client.BuildAlways, Pull: client.PullAlways})
	assert.Equal(t, both.Services["db"].PullPolicy, types.PullPolicyAlways)
	assert.Equal(t, both.Services["web"].PullPolicy, types.PullPolicyBuild)
	pulled := withPolicies(model, client.Action{Kind: client.OpUp, Pull: client.PullNever})
	assert.Equal(t, pulled.Services["web"].PullPolicy, types.PullPolicyNever)
	assert.Equal(t, model.Services["db"].PullPolicy, "")
}

func TestRunJobSurvivesAnOverlongLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell stub")
	}
	dir := t.TempDir()
	stub := "#!/bin/sh\nhead -c 3000000 /dev/zero | tr '\\\\0' 'x'\necho\necho after\nexit 0\n"
	assert.NilError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	c := &Client{runs: map[string]*client.JobRun{}}
	n, last := 0, ""
	code, err := c.RunJob(t.Context(), client.Ref{Name: "p", WorkingDir: dir}, "j", func(l client.LogLine) { n++; last = l.Text })
	assert.NilError(t, err)
	assert.Equal(t, code, 0)
	assert.Equal(t, last, "after")
	assert.Assert(t, n >= 2)
}
