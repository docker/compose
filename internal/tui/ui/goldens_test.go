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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/exp/golden"
	"gotest.tools/v3/assert"
)

// Golden frames (plain text; update with `go test ./internal/tui/ui -update`).
// Each screen is pinned at the two sizes the grid judges, 80x24 and 200x50.

var reverseVideo = regexp.MustCompile(`\x1b\[[0-9;]*7[;m]`)

type frameCase struct {
	name string
	keys []string
}

var frameCases = []frameCase{
	{"projects", nil},
	{"cockpit", []string{"enter"}},
	{"diagnosis", []string{"enter", "!"}},
	{"picker", []string{"enter", "r"}},
	{"confirm", []string{"enter", "D", "v"}},
	{"help", []string{"enter", "?"}},
	{"card", []string{"enter", "right", "right", "enter", "tab", "tab", "right"}},
	{"scope", []string{"enter", "1", "3", "8"}},
	{"build", []string{"enter", "b", "space", "down", "space"}},
	{"palette", []string{"enter", "ctrl+p"}},
	{"form", []string{"enter", "ctrl+p", "s", "t", "o", "p", "space", "s", "e", "r", "v", "i", "c", "e", "s", "tab", "down", "5"}},
	{"viewer", []string{"enter", "ctrl+p", "p", "s", "space", "l", "i", "s", "t", "space", "c", "o", "n", "t", "enter"}},
	{"settings", []string{"enter", ","}},
}

var sizes = [][2]int{{80, 24}, {200, 50}}

func TestGoldenFrames(t *testing.T) {
	for _, sz := range sizes {
		for _, fc := range frameCases {
			t.Run(fmt.Sprintf("%s-%dx%d", fc.name, sz[0], sz[1]), func(t *testing.T) {
				h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true, home: "/home/lea"})
				h.keysSeq(fc.keys...)
				h.waitFor("the initial logs and the history", func() bool {
					return h.m.ck == nil || (h.m.ck.buf.Len() >= 23 && h.m.ck.have && len(h.m.ck.acts) > 0 && (h.m.ov.kind != ovViewer || !h.m.ov.vw.running))
				})
				golden.RequireEqual(t, []byte(h.screen()))
			})
		}
	}
}

func TestGoldenBrowser(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"src/shop", "src/blog", "Documents", "Downloads"} {
		assert.NilError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	assert.NilError(t, os.WriteFile(filepath.Join(root, "src", "shop", "compose.yaml"), nil, 0o644))
	assert.NilError(t, os.WriteFile(filepath.Join(root, "src", "shop", "compose.override.yaml"), nil, 0o644))
	assert.NilError(t, os.WriteFile(filepath.Join(root, "notes.txt"), nil, 0o644))
	for _, sz := range sizes {
		t.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(t *testing.T) {
			h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true, home: root, start: filepath.Join(root, "src", "shop")})
			h.key("o")
			golden.RequireEqual(t, []byte(strings.ReplaceAll(h.screen(), root, "/home/lea")))
		})
	}
}

// The layout follows the terminal live: shrinking and growing again restores
// the exact same frame.
func TestResizeRoundTrip(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.waitFor("the initial logs", func() bool { return h.m.ck.buf.Len() >= 23 && h.m.ck.have })
	wide := h.screen()
	for _, sz := range [][2]int{{80, 24}, {120, 40}, {79, 23}, {200, 50}} {
		h.send(windowSize(sz[0], sz[1]))
		h.settle()
		lines := strings.Split(h.screen(), "\n")
		assert.Equal(t, len(lines), sz[1], "%dx%d", sz[0], sz[1])
	}
	assert.Equal(t, h.screen(), wide)
}

func TestTooSmall(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 70, h: 20, dark: true})
	h.mustContain("Terminal too small")
	h.mustContain("70×20")
}

func TestLightThemeAndNoColor(t *testing.T) {
	light := newHarness(t, harnessOpts{w: 200, h: 50, dark: false})
	light.key("enter")
	assert.Assert(t, strings.Contains(light.m.render(), "\x1b[") && strings.Contains(light.m.render(), "29;99;237"), "light uses the light tokens")
	plain := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, noColor: true})
	plain.key("enter")
	plain.waitFor("the initial logs", func() bool { return plain.m.ck.buf.Len() >= 23 })
	golden.RequireEqual(t, []byte(plain.screen()))
	// reverse video marks the selection when there is no colour
	assert.Assert(t, reverseVideo.MatchString(plain.m.render()), "reverse video")
}

// The project list with the services of the selection read from the engine.
func TestGoldenProjectPreview(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, home: "/home/lea"})
	h.advance(time.Second)
	h.advance(time.Second)
	h.mustContain("queue")
	golden.RequireEqual(t, []byte(h.screen()))
}
