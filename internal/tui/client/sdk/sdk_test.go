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
	"sync"
	"testing"
	"time"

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
