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
	"testing"

	"gotest.tools/v3/assert"
)

// Watch reports free text only (gap G3): these are the strings of today's
// internal/devwatch, pinned so that a change there breaks a test here.
func TestParseWatch(t *testing.T) {
	cases := []struct {
		line, kind, service string
	}{
		{"Watch enabled", "enabled", ""},
		{"Watch disabled", "disabled", ""},
		{`Syncing service "web" after 2 changes were detected`, "sync", "web"},
		{`Rebuilding service(s) ["api"] after changes were detected...`, "rebuild", "api"},
		{`service(s) ["api"] successfully built`, "built", "api"},
		{"Build failed. Error: boom", "failed", ""},
		{"#7 [web build 4/9] RUN npm ci", "note", ""},
	}
	for _, tc := range cases {
		ev := parseWatch(tc.line)
		assert.Equal(t, ev.kind, tc.kind, tc.line)
		assert.Equal(t, ev.service, tc.service, tc.line)
	}
	mm := buildStep.FindStringSubmatch("#7 [web build 4/9] RUN npm ci")
	assert.DeepEqual(t, mm[1:], []string{"web", "4", "9"})
}

func TestProblemsAndBlockers(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24})
	h.key("enter")
	probs := problemsOf(h.m.ck.snap)
	assert.Equal(t, len(probs), 1)
	assert.Equal(t, probs[0].service, "api")
	assert.Equal(t, probs[0].blocker, "queue") // api waits for queue (depends_on: service_healthy)
}
