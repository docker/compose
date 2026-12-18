//go:build !fsnotify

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

package watch

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

// mkTree creates the directories under root, relative and slash separated.
func mkTree(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		assert.NilError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755))
	}
}

// walkedDirs walks root as Start does and returns the directories that got a
// watch, relative to root and sorted.
func walkedDirs(t *testing.T, root string, notify []string, skip func(string) bool) []string {
	t.Helper()
	var watched []string
	d := &naiveNotify{
		notifyList: map[string]bool{},
		addWatch: func(path string) error {
			rel, err := filepath.Rel(root, path)
			assert.NilError(t, err)
			watched = append(watched, filepath.ToSlash(rel))
			return nil
		},
	}
	for _, path := range notify {
		d.notifyList[filepath.Join(root, filepath.FromSlash(path))] = true
	}
	d.SkipDirs(skip)

	assert.NilError(t, d.watchRecursively(root))
	slices.Sort(watched)
	return watched
}

func underAny(root string, prefixes ...string) func(string) bool {
	return func(dir string) bool {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return false
		}
		rel = filepath.ToSlash(rel)
		for _, prefix := range prefixes {
			if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
				return true
			}
		}
		return false
	}
}

func TestWalkAndAddSkipDirs(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	mkTree(t, root, "src/a", "node_modules/pkg/lib", "node_modules/other", ".git/objects", "dist")
	// a symlink to a directory is never followed, with or without skipping
	if runtime.GOOS != "windows" {
		assert.NilError(t, os.Symlink(filepath.Join(root, "node_modules"), filepath.Join(root, "src", "link")))
	}

	all := []string{".", ".git", ".git/objects", "dist", "node_modules", "node_modules/other", "node_modules/pkg", "node_modules/pkg/lib", "src", "src/a"}
	tests := []struct {
		name   string
		notify []string
		skip   func(string) bool
		want   []string
	}{
		{name: "no skip function watches everything", notify: []string{"."}, skip: nil, want: all},
		{name: "skip function that skips nothing", notify: []string{"."}, skip: func(string) bool { return false }, want: all},
		{
			name: "skipped subtrees are not walked", notify: []string{"."}, skip: underAny(root, "node_modules", ".git"),
			want: []string{".", "dist", "src", "src/a"},
		},
		{name: "the watched root is never skipped", notify: []string{"."}, skip: func(string) bool { return true }, want: []string{"."}},
		{
			name: "a watched path below a skipped directory keeps its ancestors", notify: []string{".", "node_modules/pkg"},
			skip: underAny(root, "node_modules"),
			want: []string{".", ".git", ".git/objects", "dist", "node_modules", "node_modules/pkg", "src", "src/a"},
		},
		{
			name: "a watched path that does not exist yet keeps its ancestors", notify: []string{".", "node_modules/missing/file"},
			skip: underAny(root, "node_modules"),
			want: []string{".", ".git", ".git/objects", "dist", "node_modules", "src", "src/a"},
		},
		{
			name: "only the watched paths and their ancestors are exempt", notify: []string{"src", "node_modules/pkg"},
			skip: func(string) bool { return true },
			want: []string{".", "node_modules", "node_modules/pkg", "src"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := walkedDirs(t, root, tt.notify, tt.skip)
			assert.DeepEqual(t, got, tt.want)
		})
	}
}

// The skip function only applies to the initial walk: a directory created or
// moved in later is walked and watched as it always was, so that the watches of
// a directory moved around keep reporting the right path.
func TestWalkAndNotifyIgnoresSkipDirs(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	mkTree(t, root, "node_modules/new/sub")
	assert.NilError(t, os.WriteFile(filepath.Join(root, "node_modules", "new", "sub", "f.js"), []byte("x"), 0o644))

	var watched []string
	d := &naiveNotify{
		notifyList:    map[string]bool{root: true},
		wrappedEvents: make(chan FileEvent, 10),
		addWatch: func(path string) error {
			watched = append(watched, path)
			return nil
		},
	}
	d.SkipDirs(func(string) bool { return true })
	newDir := filepath.Join(root, "node_modules", "new")

	assert.NilError(t, filepath.WalkDir(newDir, d.walkAndNotify(newDir)))

	assert.DeepEqual(t, watched, []string{newDir, filepath.Join(newDir, "sub")})
	close(d.wrappedEvents)
	var events []string
	for e := range d.wrappedEvents {
		events = append(events, string(e))
	}
	assert.DeepEqual(t, events, []string{newDir, filepath.Join(newDir, "sub"), filepath.Join(newDir, "sub", "f.js")})
}

// Skipping directories is what lowers the number of inotify watches.
func TestStartWithSkipDirsWatchesFewerDirs(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	mkTree(t, root, "src/a", "node_modules/pkg/lib", "node_modules/other", ".git/objects")

	numWatches := func(skip func(string) bool) int64 {
		n, err := NewWatcher([]string{root})
		assert.NilError(t, err)
		defer func() { assert.NilError(t, n.Close()) }()
		if skip != nil {
			n.(*naiveNotify).SkipDirs(skip)
		}
		assert.NilError(t, n.Start())
		return n.(*naiveNotify).numWatches
	}

	assert.Equal(t, numWatches(nil), int64(9))
	assert.Equal(t, numWatches(underAny(root, "node_modules", ".git")), int64(3))
}
