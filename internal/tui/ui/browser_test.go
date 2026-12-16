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
	"testing"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// The browser reaches any directory on disk, not only the children of the
// directory the TUI was started in (human feedback on the sibling branch).
func TestBrowserNavigatesAboveTheStartDirectory(t *testing.T) {
	root := t.TempDir()
	start := filepath.Join(root, "a", "b", "start")
	assert.NilError(t, os.MkdirAll(start, 0o755))
	assert.NilError(t, os.MkdirAll(filepath.Join(root, "elsewhere", "app"), 0o755))
	assert.NilError(t, os.WriteFile(filepath.Join(root, "elsewhere", "app", "compose.yaml"), []byte("services: {}\n"), 0o644))

	f := fake.Shop()
	app := client.Ref{Name: "app", WorkingDir: filepath.Join(root, "elsewhere", "app"), ConfigFiles: []string{filepath.Join(root, "elsewhere", "app", "compose.yaml")}}
	f.AddProject(client.ProjectSummary{Ref: app, Status: "exited(1)", Stopped: 1}, client.Snapshot{Loaded: true, Services: []client.Service{{Name: "web", Desired: 1}}}, nil, app.ConfigFiles[0])

	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, home: root, start: start, fake: f})
	h.key("o")
	assert.Equal(t, h.m.br.dir, start)

	// up through every parent, past the start directory and the home
	for _, want := range []string{filepath.Join(root, "a", "b"), filepath.Join(root, "a"), root, filepath.Dir(root)} {
		h.key("left")
		assert.Equal(t, h.m.br.dir, want)
	}
	// all the way to the root of the filesystem
	h.key("/")
	assert.Equal(t, h.m.br.dir, rootOf(root))
	h.key("~")
	assert.Equal(t, h.m.br.dir, root)

	// a typed path anywhere, then open the compose file found there
	h.key("g")
	h.key("ctrl+u")
	for _, r := range filepath.Join(root, "elsewhere", "app") {
		h.key(string(r))
	}
	h.key("enter")
	assert.Equal(t, h.m.br.dir, filepath.Join(root, "elsewhere", "app"))
	h.mustContain("compose project here: compose.yaml")
	h.key("o")
	assert.Equal(t, h.m.screen, scrCockpit)
	assert.Equal(t, h.m.ck.ref.Name, "app")
}

func TestBrowserJumpsToKnownProjectFolders(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true, home: t.TempDir(), start: t.TempDir()})
	h.key("o")
	h.mustContain("projects known to the engine")
	assert.Assert(t, len(h.m.br.known) > 0)
}

func TestNoComposeFileHereStillOpensTheProjectList(t *testing.T) {
	f := fake.Shop()
	f.SetHere(nil) // the working directory has no compose file
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true, fake: f})
	h.mustContain("Compose projects")
	h.mustContain("shop")
	h.mustContain("o  browse folders")
}

func TestEmptyEngineShowsAnEmptyState(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true, fake: fake.New()})
	h.mustContain("No Compose project yet")
	h.mustContain("browse folders and open a compose file")
}

// A folder with many entries shows as many as the screen allows, not just
// the handful the list was sized for before the folder was read.
func TestBrowserListGrowsToTheFolder(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 30; i++ {
		assert.NilError(t, os.Mkdir(filepath.Join(root, fmt.Sprintf("dir%02d", i)), 0o755))
	}
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, home: root, start: root})
	h.key("o")
	h.waitContain("dir20")
	assert.Assert(t, !h.contains("dir29"), "the list is capped to the screen")
	h.key("end")
	h.mustContain("dir29")
}
