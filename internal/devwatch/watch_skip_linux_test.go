//go:build linux && !fsnotify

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

package devwatch

import (
	"expvar"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"

	"github.com/docker/compose/v5/pkg/watch"
)

// The watchers walking the tree to watch every directory must accept the
// directories to leave out: the interface is only found by a type assertion.
func TestNaiveWatcherSkipsDirs(t *testing.T) {
	w, err := watch.NewWatcher([]string{t.TempDir()})
	assert.NilError(t, err)
	defer func() { assert.NilError(t, w.Close()) }()

	_, ok := w.(dirSkipper)

	assert.Assert(t, ok, "the watcher does not implement dirSkipper")
}

// recorder collects the events of a watcher, so that none ever blocks it.
type recorder struct {
	events chan watch.FileEvent
}

func startRecorder(t *testing.T, root string, skip func(string) bool) (*recorder, int64) {
	t.Helper()
	before := watchCount(t)
	w, err := watch.NewWatcher([]string{root, filepath.Join(root, "node_modules", "pkg")})
	assert.NilError(t, err)
	if skip != nil {
		w.(dirSkipper).SkipDirs(skip)
	}
	assert.NilError(t, w.Start())
	t.Cleanup(func() { assert.NilError(t, w.Close()) })
	r := &recorder{events: make(chan watch.FileEvent, 4096)}
	go func() {
		for e := range w.Events() {
			r.events <- e
		}
	}()
	return r, watchCount(t) - before
}

func watchCount(t *testing.T) int64 {
	t.Helper()
	n, err := strconv.ParseInt(expvar.Get("watch.naive.numberOfWatches").String(), 10, 64)
	assert.NilError(t, err)
	return n
}

// until returns the events up to the one of sentinel, inotify delivering the
// events of a watcher in the order they happened.
func (r *recorder) until(t *testing.T, sentinel string) []watch.FileEvent {
	t.Helper()
	var got []watch.FileEvent
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e := <-r.events:
			if string(e) == sentinel {
				return got
			}
			got = append(got, e)
		case <-timeout:
			t.Fatalf("no event for %s, got %v", sentinel, got)
		}
	}
}

// delivered is what a batch of events turns into: the rule and the path of
// every one the rules do not ignore.
func delivered(root string, rules []watchRule, events []watch.FileEvent) []string {
	set := map[string]bool{}
	for _, e := range events {
		if strings.HasPrefix(filepath.Base(string(e)), "sentinel-") {
			continue
		}
		for _, rule := range rules {
			if m := rule.Matches(e); m != nil {
				rel, _ := filepath.Rel(root, m.HostPath)
				set[rule.service+":"+filepath.ToSlash(rel)+":"+m.ContainerPath] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Not watching the directories every rule ignores must not change what the
// rules get: the same script of changes is done once, two watchers on the same
// tree look at it, one watching every directory, the other leaving out the
// ignored ones, and the rules must get the same events from both.
func TestSkippedDirsDeliverTheSameEvents(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	for _, dir := range []string{
		"src/old", ".git/objects", "node_modules/dep", "node_modules/keep", "node_modules/pkg", "vendor/lib", "vendor/keep",
	} {
		assert.NilError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755))
	}
	for _, file := range []string{"src/b.go", "src/old/f", "node_modules/dep/x.js", "node_modules/pkg/x", ".git/HEAD"} {
		assert.NilError(t, os.WriteFile(filepath.Join(root, filepath.FromSlash(file)), []byte("x"), 0o644))
	}
	rules := rulesFor(t, root,
		skipService{triggers: []types.Trigger{syncTrigger(".", "node_modules/", "dist/", "vendor/", "!vendor/keep")}},
		skipService{triggers: []types.Trigger{{Path: "node_modules/pkg", Action: types.WatchActionRebuild}}},
	)

	all, allWatches := startRecorder(t, root, nil)
	skipping, skippingWatches := startRecorder(t, root, ignoredByAllRules(rules))
	// .git, .git/objects, node_modules/dep, node_modules/keep and vendor/lib, but not vendor, which has an exception
	assert.Equal(t, allWatches-skippingWatches, int64(5))

	write := func(path string) func() {
		return func() {
			assert.NilError(t, os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte("y"), 0o644))
		}
	}
	mkdir := func(path string) func() {
		return func() { assert.NilError(t, os.Mkdir(filepath.Join(root, filepath.FromSlash(path)), 0o755)) }
	}
	rename := func(from, to string) func() {
		return func() {
			assert.NilError(t, os.Rename(filepath.Join(root, filepath.FromSlash(from)), filepath.Join(root, filepath.FromSlash(to))))
		}
	}
	remove := func(path string) func() {
		return func() { assert.NilError(t, os.Remove(filepath.Join(root, filepath.FromSlash(path)))) }
	}
	symlink := func(target, link string) func() {
		return func() { assert.NilError(t, os.Symlink(target, filepath.Join(root, filepath.FromSlash(link)))) }
	}

	steps := []struct {
		name string
		do   func()
		want []string
	}{
		{name: "a source file", do: write("src/a.go"), want: []string{"svcA:src/a.go:/app/src/a.go"}},
		{name: "a dependency, ignored", do: write("node_modules/dep/x.js")},
		{name: "a dependency of a rebuild trigger", do: write("node_modules/pkg/x"), want: []string{"svcB:node_modules/pkg/x:"}},
		{name: "a git object, ignored", do: write(".git/HEAD")},
		{name: "a file of an ignored directory, excepted", do: write("vendor/keep/z"), want: []string{"svcA:vendor/keep/z:/app/vendor/keep/z"}},
		{name: "a file of an ignored directory", do: write("vendor/lib/y")},
		{name: "a new directory", do: mkdir("src/new"), want: []string{"svcA:src/new:/app/src/new"}},
		{name: "a file of the new directory", do: write("src/new/f"), want: []string{"svcA:src/new/f:/app/src/new/f"}},
		{name: "a new ignored directory", do: mkdir("node_modules/newpkg")},
		{name: "a file of the new ignored directory", do: write("node_modules/newpkg/f")},
		{name: "a new top-level ignored directory", do: mkdir("dist")},
		{name: "a file of the new top-level ignored directory", do: write("dist/out")},
		{name: "a removed file", do: remove("src/a.go"), want: []string{"svcA:src/a.go:/app/src/a.go"}},
		{
			name: "a renamed file", do: rename("src/b.go", "src/c.go"),
			want: []string{"svcA:src/b.go:/app/src/b.go", "svcA:src/c.go:/app/src/c.go"},
		},
		{
			name: "an ignored directory moved to the sources", do: rename("node_modules/dep", "src/dep"),
			want: []string{"svcA:src/dep:/app/src/dep", "svcA:src/dep/x.js:/app/src/dep/x.js"},
		},
		{name: "a file of the moved directory", do: write("src/dep/x.js"), want: []string{"svcA:src/dep/x.js:/app/src/dep/x.js"}},
		{name: "a source directory moved to the ignored one", do: rename("src/old", "node_modules/old"), want: []string{"svcA:src/old:/app/src/old"}},
		{name: "a file of the directory moved there", do: write("node_modules/old/f")},
		{name: "a file of an ignored directory of the watcher's own", do: write("node_modules/keep/x")},
		{name: "a link to an ignored directory", do: symlink("../node_modules/keep", "src/link"), want: []string{"svcA:src/link:/app/src/link"}},
		{name: "a file written through the link", do: write("src/link/y")},
	}
	for i, step := range steps {
		step.do()
		sentinel := filepath.Join(root, "sentinel-"+strconv.Itoa(i))
		assert.NilError(t, os.WriteFile(sentinel, nil, 0o644))

		gotAll := all.until(t, sentinel)
		gotSkipping := skipping.until(t, sentinel)

		wantAll, wantSkipping := delivered(root, rules, gotAll), delivered(root, rules, gotSkipping)
		assert.Assert(t, cmp.DeepEqual(wantAll, wantSkipping), step.name)
		assert.Assert(t, cmp.DeepEqual(wantAll, sortedOrEmpty(step.want)), step.name)
		for _, e := range gotSkipping {
			assert.Assert(t, slices.Contains(gotAll, e), "%s: %s only seen by the watcher skipping directories", step.name, e)
		}
	}
}

func sortedOrEmpty(s []string) []string {
	out := slices.Clone(s)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return out
}
