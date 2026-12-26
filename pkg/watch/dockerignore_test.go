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

package watch

import (
	"path/filepath"
	"testing"
)

func TestNewDockerPatternMatcher(t *testing.T) {
	tests := []struct {
		name         string
		repoRoot     string
		patterns     []string
		expectedErr  bool
		expectedRoot string
		expectedPat  []string
	}{
		{
			name:         "Basic patterns without wildcard",
			repoRoot:     "/repo",
			patterns:     []string{"dir1/", "file.txt"},
			expectedErr:  false,
			expectedRoot: "/repo",
			expectedPat:  []string{"/repo/dir1", "/repo/file.txt"},
		},
		{
			name:         "Patterns with exclusion",
			repoRoot:     "/repo",
			patterns:     []string{"dir1/", "!file.txt"},
			expectedErr:  false,
			expectedRoot: "/repo",
			expectedPat:  []string{"/repo/dir1", "!/repo/file.txt"},
		},
		{
			name:         "Wildcard with exclusion",
			repoRoot:     "/repo",
			patterns:     []string{"*", "!file.txt"},
			expectedErr:  false,
			expectedRoot: "/repo",
			expectedPat:  []string{"/repo/*", "!/repo/file.txt"},
		},
		{
			name:         "No patterns",
			repoRoot:     "/repo",
			patterns:     []string{},
			expectedErr:  false,
			expectedRoot: "/repo",
			expectedPat:  nil,
		},
		{
			name:         "Only exclusion pattern",
			repoRoot:     "/repo",
			patterns:     []string{"!file.txt"},
			expectedErr:  false,
			expectedRoot: "/repo",
			expectedPat:  []string{"!/repo/file.txt"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Call the function with the test data
			matcher, err := NewDockerPatternMatcher(tt.repoRoot, tt.patterns)

			// Check if we expect an error
			if (err != nil) != tt.expectedErr {
				t.Fatalf("expected error: %v, got: %v", tt.expectedErr, err)
			}

			// If no error is expected, check the output
			if !tt.expectedErr {
				if matcher.repoRoot != tt.expectedRoot {
					t.Errorf("expected root: %v, got: %v", tt.expectedRoot, matcher.repoRoot)
				}

				// Compare patterns
				actualPatterns := matcher.matcher.Patterns()
				if len(actualPatterns) != len(tt.expectedPat) {
					t.Fatalf("expected patterns length: %v, got: %v", len(tt.expectedPat), len(actualPatterns))
				}

				for i, expectedPat := range tt.expectedPat {
					actualPatternStr := actualPatterns[i].String()
					if actualPatterns[i].Exclusion() {
						actualPatternStr = "!" + actualPatternStr
					}
					if actualPatternStr != expectedPat {
						t.Errorf("expected pattern: %v, got: %v", expectedPat, actualPatterns[i])
					}
				}
			}
		})
	}
}

func TestDockerPatternMatcherAllowListAndDenyList(t *testing.T) {
	const root = "/repo"
	tests := []struct {
		name         string
		dockerignore string
		cases        map[string]bool
	}{
		{
			name:         "allow-list (* then !src)",
			dockerignore: "*\n!src\n",
			cases: map[string]bool{
				"data/log":        true,
				"README.md":       true,
				"src":             false,
				"src/main.go":     false,
				"src/sub/deep.go": false,
			},
		},
		{
			name:         "nested allow-list (* then !src/app)",
			dockerignore: "*\n!src/app\n",
			cases: map[string]bool{
				"data/log":               true,
				"src/other/foo.go":       true,
				"src/app":                false,
				"src/app/main.go":        false,
				"src/app/nested/util.go": false,
			},
		},
		{
			name:         "allow-list with nested re-exclusion",
			dockerignore: "*\n!src\nsrc/secret.txt\nsrc/tmp\n",
			cases: map[string]bool{
				"data/log":      true,
				"src/main.go":   false,
				"src/secret.txt": true,
				"src/tmp/cache": true,
			},
		},
		{
			name:         "deny-list with nested exception",
			dockerignore: "data\n*.log\n!data/keep.txt\n",
			cases: map[string]bool{
				"data/other.txt": true,
				"data/keep.txt":  false,
				"app.log":        true,
				"src/main.go":    false,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matcher, err := DockerIgnoreTesterFromContents(root, tt.dockerignore)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for rel, wantIgnored := range tt.cases {
				got, err := matcher.Matches(filepath.Join(root, rel))
				if err != nil {
					t.Fatalf("Matches(%q) returned error: %v", rel, err)
				}
				if got != wantIgnored {
					t.Errorf("Matches(%q) = %v, want %v", rel, got, wantIgnored)
				}
			}
		})
	}
}
