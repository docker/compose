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
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

// MatchesEntireDir lets a caller leave a directory alone. Whenever it says yes,
// every path below the directory has to be ignored too: an exclusion that may
// re-include something underneath must therefore make it say no.
func TestDockerPathMatcherMatchesEntireDir(t *testing.T) {
	const root = "/repo"
	tests := []struct {
		name     string
		patterns []string
		dir      string
		want     bool
	}{
		{name: "plain directory", patterns: []string{"node_modules"}, dir: "node_modules", want: true},
		{name: "trailing slash", patterns: []string{"node_modules/"}, dir: "node_modules", want: true},
		{name: "nested directory matched at any depth", patterns: []string{"**/node_modules"}, dir: "a/node_modules", want: true},
		{name: "directory below a matching one", patterns: []string{"node_modules"}, dir: "node_modules/pkg", want: true},
		{name: "directory that does not match", patterns: []string{"node_modules"}, dir: "src", want: false},
		{name: "literal exclusion below", patterns: []string{"node_modules", "!node_modules/keep"}, dir: "node_modules", want: false},
		{name: "literal exclusion elsewhere", patterns: []string{"node_modules", "!src/keep"}, dir: "node_modules", want: true},
		{name: "wildcard exclusion at any depth", patterns: []string{"node_modules", "!**/keep.txt"}, dir: "node_modules", want: false},
		{name: "wildcard exclusion one level down", patterns: []string{"node_modules", "!*/keep.txt"}, dir: "node_modules", want: false},
		{name: "wildcard exclusion in the middle", patterns: []string{"node_modules", "!node_modules/*/keep"}, dir: "node_modules", want: false},
		{name: "wildcard exclusion below the directory", patterns: []string{"node_modules", "!node_modules/pkg/*.js"}, dir: "node_modules", want: false},
		{name: "wildcard exclusion on a sibling", patterns: []string{"node_modules", "!src/*.go"}, dir: "node_modules", want: true},
		{name: "exclusion deeper than the directory", patterns: []string{"node_modules", "!node_modules/pkg/keep"}, dir: "node_modules/other", want: true},
		{name: "exclusion of the directory itself", patterns: []string{"node_modules", "!node_modules"}, dir: "node_modules", want: false},
		{name: "allow-list pattern", patterns: []string{"*", "!src"}, dir: "src", want: false},
		{name: "allow-list excluded dir", patterns: []string{"*", "!src"}, dir: "data", want: true},
		{name: "nested allow-list parent dir", patterns: []string{"*", "!src/app"}, dir: "src", want: false},
		{name: "nested allow-list excluded sibling", patterns: []string{"*", "!src/app"}, dir: "data", want: true},
		{name: "allow-list with re-excluded subdir", patterns: []string{"*", "!src", "src/tmp"}, dir: "src/tmp", want: true},
		// A known limit, on the safe side: the directory itself is not matched.
		{name: "contents only pattern", patterns: []string{"node_modules/**"}, dir: "node_modules", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := NewDockerPatternMatcher(root, tt.patterns)
			assert.NilError(t, err)
			dir := filepath.Join(root, tt.dir)

			got, err := m.MatchesEntireDir(dir)

			assert.NilError(t, err)
			assert.Equal(t, got, tt.want)
			if got {
				for _, below := range []string{"keep", "keep.txt", "x/keep", "x/keep.txt", "a/b/c.js"} {
					ignored, err := m.Matches(filepath.Join(dir, below))
					assert.NilError(t, err)
					assert.Assert(t, ignored, "%s is below a directory reported entirely ignored", below)
				}
			}
		})
	}
}

func TestDockerPathMatcherMatchesEntireDirOutsideRoot(t *testing.T) {
	m, err := NewDockerPatternMatcher("/", []string{"**/.git"})
	assert.NilError(t, err)

	for dir, want := range map[string]bool{"/work/project/.git": true, "/work/.git/objects": true, "/work/.github": false} {
		got, err := m.MatchesEntireDir(dir)
		assert.NilError(t, err)
		assert.Equal(t, got, want, dir)
	}
}
