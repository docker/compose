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
	"time"

	"gotest.tools/v3/assert"
)

// A toast leaves the screen when its timer fires, and the timer's length is the model's to choose.
func TestNoteExpiresAfterItsTTL(t *testing.T) {
	h := newHarness(t, harnessOpts{noteTTL: 10 * time.Millisecond})
	m, c := h.m.toast("hello", false)
	h.m = m
	assert.Equal(t, h.m.note.text, "hello")
	assert.Assert(t, c != nil)
	start := time.Now()
	msg := c()
	assert.Assert(t, time.Since(start) < time.Second, "the timer must use the injected TTL, not 6 s")
	h.send(msg.(noteMsg))
	assert.Equal(t, h.m.note.text, "")
}

// A stale timer (a newer toast replaced the note) leaves the current one alone, and a negative TTL arms no timer.
func TestNoteWithoutTimerStaysUntilReplaced(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	m, c := h.m.toast("first", false)
	assert.Assert(t, c == nil, "no timer is armed under a negative TTL")
	m, _ = m.toast("second", true)
	h.m = m
	h.send(noteMsg{id: 1}) // the first note's timer, had it fired
	assert.Equal(t, h.m.note.text, "second")
}

func TestDefaultNoteTTLIsSixSeconds(t *testing.T) {
	assert.Equal(t, noteTTL, 6*time.Second)
}
