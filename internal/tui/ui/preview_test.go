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
	"fmt"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// Iteration 22: the project list previews the services of the selection.

func TestProjectPreviewListsServices(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
	h.advance(time.Second)
	h.advance(time.Second)
	h.mustContain("Services")
	h.mustContain("queue")
	h.mustContain("starting")
	h.key("down") // mailer
	h.advance(time.Second)
	h.advance(time.Second)
	h.mustContain("smtp")
}

func TestPreviewIsReadOncePerWindow(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
	for i := 0; i < 8; i++ {
		h.advance(time.Second) // 8 s: two reads at most for the selected project
	}
	_, ok := h.m.previews["shop"]
	assert.Assert(t, ok)
	assert.Equal(t, len(h.m.previewBusy), 0)
}

func TestPreviewCacheIsBounded(t *testing.T) {
	m := Model{}
	for i := 0; i < previewMax*2; i++ {
		m = m.onPreview(previewMsg{name: fmt.Sprintf("p%03d", i), at: fake.Clock.Add(time.Duration(i) * time.Second)})
	}
	assert.Equal(t, len(m.previews), previewMax)
	_, oldest := m.previews["p000"]
	_, newest := m.previews[fmt.Sprintf("p%03d", previewMax*2-1)]
	assert.Assert(t, !oldest && newest) // the oldest answers go first
}
