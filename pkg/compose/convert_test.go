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

package compose

import (
	"testing"
	"time"

	compose "github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"
)

func TestToSeconds(t *testing.T) {
	assert.Assert(t, ToSeconds(nil) == nil)

	tests := []struct {
		name  string
		input time.Duration
		want  int
	}{
		{name: "zero", input: 0, want: 0},
		{name: "half second rounds up", input: 500 * time.Millisecond, want: 1},
		{name: "exact second unchanged", input: time.Second, want: 1},
		{name: "fractional rounds up", input: 1500 * time.Millisecond, want: 2},
		{name: "whole seconds unchanged", input: 10 * time.Second, want: 10},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := compose.Duration(tc.input)
			got := ToSeconds(&d)
			assert.Assert(t, got != nil)
			assert.Equal(t, *got, tc.want)
		})
	}
}
