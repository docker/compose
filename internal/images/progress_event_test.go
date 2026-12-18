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

package images

import (
	"context"
	"testing"

	"github.com/moby/moby/api/types/jsonstream"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/pkg/api"
)

type progressRecorder struct {
	events []api.Resource
}

func (r *progressRecorder) Start(context.Context, string) {}
func (r *progressRecorder) Done(string, bool)             {}
func (r *progressRecorder) On(events ...api.Resource)     { r.events = append(r.events, events...) }

func TestToPullProgressEventDetails(t *testing.T) {
	tests := []struct {
		name     string
		message  jsonstream.Message
		expected string
	}{
		{
			name: "downloading reports current and total",
			message: jsonstream.Message{
				ID:       "layer",
				Status:   downloadingPhase,
				Progress: &jsonstream.Progress{Current: 12_000_000, Total: 30_000_000},
			},
			expected: "    12MB/30MB",
		},
		{
			name: "downloading past the reported total shows only the current size",
			message: jsonstream.Message{
				ID:       "layer",
				Status:   downloadingPhase,
				Progress: &jsonstream.Progress{Current: 40_000_000, Total: 30_000_000},
			},
			expected: "    40MB",
		},
		{
			name: "non-byte units are kept",
			message: jsonstream.Message{
				ID:       "layer",
				Status:   extractingPhase,
				Progress: &jsonstream.Progress{Current: 12, Total: 30, Units: "Mb"},
			},
			expected: "12/30 Mb",
		},
		{
			name: "error message is reported as details",
			message: jsonstream.Message{
				ID:       "layer",
				Status:   downloadingPhase,
				Progress: &jsonstream.Progress{Current: 1, Total: 2},
				Error:    &jsonstream.Error{Message: "boom"},
			},
			expected: "boom",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &progressRecorder{}
			toPullProgressEvent("Image app", tc.message, recorder)
			assert.Equal(t, len(recorder.events), 1)
			assert.Equal(t, recorder.events[0].Details, tc.expected)
		})
	}
}
