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
	"strings"
	"testing"

	"github.com/moby/moby/api/types/jsonstream"
	"gotest.tools/v3/assert"
)

func TestDecodeProgressStream(t *testing.T) {
	var ids []string
	err := decodeProgressStream(strings.NewReader(`{"id":"a"}{"id":"b"}`), func(jm jsonstream.Message) { ids = append(ids, jm.ID) })
	assert.NilError(t, err)
	assert.DeepEqual(t, ids, []string{"a", "b"})

	ids = nil
	err = decodeProgressStream(strings.NewReader(`{"id":"a"}{"errorDetail":{"message":"boom"}}{"id":"c"}`), func(jm jsonstream.Message) { ids = append(ids, jm.ID) })
	assert.Error(t, err, "boom")
	assert.DeepEqual(t, ids, []string{"a"})

	assert.Assert(t, decodeProgressStream(strings.NewReader(`{"id":`), func(jsonstream.Message) {}) != nil)
}

func TestProgressPercent(t *testing.T) {
	assert.Equal(t, progressPercent(50, 200), 25)
	assert.Equal(t, progressPercent(300, 200), 100)
}

func TestProgressText(t *testing.T) {
	tests := []struct {
		name     string
		progress jsonstream.Progress
		expected string
	}{
		{
			name:     "nothing reported",
			progress: jsonstream.Progress{},
			expected: "",
		},
		{
			name:     "bytes with total",
			progress: jsonstream.Progress{Current: 12_000_000, Total: 30_000_000},
			expected: "    12MB/30MB",
		},
		{
			name:     "bytes without total",
			progress: jsonstream.Progress{Current: 12_000_000},
			expected: "    12MB",
		},
		{
			name:     "bytes past the reported total",
			progress: jsonstream.Progress{Current: 40_000_000, Total: 30_000_000},
			expected: "    40MB",
		},
		{
			name:     "units with total",
			progress: jsonstream.Progress{Current: 12, Total: 30, Units: "Mb"},
			expected: "12/30 Mb",
		},
		{
			name:     "units past the reported total",
			progress: jsonstream.Progress{Current: 40, Total: 30, Units: "Mb"},
			expected: "40 Mb",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, progressText(&tc.progress), tc.expected)
		})
	}
}
