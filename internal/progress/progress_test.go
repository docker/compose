/*
   Copyright 2020 Docker Compose CLI authors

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

package progress

import (
	"testing"

	"github.com/moby/moby/api/types/jsonstream"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/pkg/api"
)

func TestEvents(t *testing.T) {
	assert.DeepEqual(t, Creating("web"), api.Resource{ID: "web", Status: api.Working, Text: api.StatusCreating})
	assert.DeepEqual(t, Created("web"), api.Resource{ID: "web", Status: api.Done, Text: api.StatusCreated})
	assert.DeepEqual(t, Removing("web"), api.Resource{ID: "web", Status: api.Working, Text: api.StatusRemoving})
	assert.DeepEqual(t, Removed("web"), api.Resource{ID: "web", Status: api.Done, Text: api.StatusRemoved})
	assert.DeepEqual(t, Stopping("web"), api.Resource{ID: "web", Status: api.Working, Text: api.StatusStopping})
	assert.DeepEqual(t, Stopped("web"), api.Resource{ID: "web", Status: api.Done, Text: api.StatusStopped})
	assert.DeepEqual(t, Waiting("web"), api.Resource{ID: "web", Status: api.Working, Text: api.StatusWaiting})
	assert.DeepEqual(t, Healthy("web"), api.Resource{ID: "web", Status: api.Done, Text: api.StatusHealthy})
	assert.DeepEqual(t, Exited("web"), api.Resource{ID: "web", Status: api.Done, Text: api.StatusExited})
	assert.DeepEqual(t, Skipped("web", "why"), api.Resource{ID: "web", Status: api.Warning, Text: "Skipped: why"})
	assert.DeepEqual(t, Error("web", "boom"), api.Resource{ID: "web", Status: api.Error, Text: api.StatusError, Details: "boom"})
	assert.DeepEqual(t, New("web", api.Warning, "Skipped", "why"), api.Resource{ID: "web", Status: api.Warning, Text: "Skipped", Details: "why"})
	assert.DeepEqual(t, New("web", api.Warning, "Skipped"), api.Resource{ID: "web", Status: api.Warning, Text: "Skipped"})
}

func TestProgressText(t *testing.T) {
	testCases := []struct {
		name     string
		progress jsonstream.Progress
		expected string
	}{
		{
			name:     "nothing reported yet",
			expected: "",
		},
		{
			name:     "current only",
			progress: jsonstream.Progress{Current: 12_000_000},
			expected: "    12MB",
		},
		{
			name:     "current only, with units",
			progress: jsonstream.Progress{Current: 12, Units: "layers"},
			expected: "12 layers",
		},
		{
			name:     "current and total",
			progress: jsonstream.Progress{Current: 12_000_000, Total: 30_000_000},
			expected: "[====================>                              ]     12MB/30MB",
		},
		{
			name:     "current and total, with units",
			progress: jsonstream.Progress{Current: 12, Total: 30, Units: "layers"},
			expected: "[====================>                              ] 12/30 layers",
		},
		{
			name:     "completed",
			progress: jsonstream.Progress{Current: 30_000_000, Total: 30_000_000},
			expected: "[==================================================>]     30MB/30MB",
		},
		{
			name:     "counts hidden",
			progress: jsonstream.Progress{Current: 12_000_000, Total: 30_000_000, HideCounts: true},
			expected: "[====================>                              ] ",
		},
		{
			name:     "current over total",
			progress: jsonstream.Progress{Current: 30_000_000, Total: 20_000_000},
			expected: "[==================================================>]     30MB",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, ProgressText(&tc.progress), tc.expected)
		})
	}
}
