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
	"os"
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/pkg/watch"
)

// skipService is a service of a project, with the files of its watch rules.
type skipService struct {
	// dockerignore, when set, is written at the root and the service builds from it
	dockerignore string
	triggers     []types.Trigger
}

// rulesFor builds the watch rules of the services as Watch does, the trigger
// paths being relative to root.
func rulesFor(t *testing.T, root string, services ...skipService) []watchRule {
	t.Helper()
	var rules []watchRule
	for i, svc := range services {
		config := &types.DevelopConfig{}
		for _, trigger := range svc.triggers {
			trigger.Path = filepath.Join(root, trigger.Path)
			config.Watch = append(config.Watch, trigger)
		}
		service := types.ServiceConfig{Name: "svc" + string(rune('A'+i))}
		if svc.dockerignore != "" {
			assert.NilError(t, os.WriteFile(filepath.Join(root, ".dockerignore"), []byte(svc.dockerignore), 0o644))
			service.Build = &types.BuildConfig{Context: root, Dockerfile: "Dockerfile"}
		}
		serviceRules, err := getWatchRules(config, service)
		assert.NilError(t, err)
		rules = append(rules, serviceRules...)
	}
	return rules
}

func syncTrigger(path string, ignore ...string) types.Trigger {
	return types.Trigger{Path: path, Action: types.WatchActionSync, Target: "/app", Ignore: ignore}
}

func TestIgnoredByAllRules(t *testing.T) {
	tests := []struct {
		name     string
		services []skipService
		// skipped lists the directories, relative to the root, that are left
		// unwatched; watched the ones that are not
		skipped []string
		watched []string
	}{
		{
			name:     "directory ignored by the only rule",
			services: []skipService{{triggers: []types.Trigger{syncTrigger(".", "node_modules/")}}},
			skipped:  []string{"node_modules", "node_modules/pkg/lib"},
			watched:  []string{".", "src", "app/node_modules", ".."},
		},
		{
			name:     "a directory no rule covers is left to the watcher",
			services: []skipService{{triggers: []types.Trigger{syncTrigger("src", "node_modules/")}}},
			skipped:  []string{"src/node_modules"},
			watched:  []string{"node_modules", "other"},
		},
		{
			name:     ".git at any depth, but not .github",
			services: []skipService{{triggers: []types.Trigger{syncTrigger(".")}}},
			skipped:  []string{".git", "vendor/lib/.git"},
			watched:  []string{".github", ".gitlab/ci", "src"},
		},
		{
			name: "ignored by one rule but not by another",
			services: []skipService{
				{triggers: []types.Trigger{syncTrigger(".", "node_modules/")}},
				{triggers: []types.Trigger{syncTrigger(".")}},
			},
			skipped: []string{".git"},
			watched: []string{"node_modules", "node_modules/pkg"},
		},
		{
			name: "ignored by every rule that covers it",
			services: []skipService{
				{triggers: []types.Trigger{syncTrigger(".", "node_modules/", "dist/")}},
				{triggers: []types.Trigger{syncTrigger("src"), syncTrigger(".", "node_modules/", "dist/")}},
			},
			skipped: []string{"node_modules", "dist"},
			watched: []string{"src", "src/dist"},
		},
		{
			name: "a rebuild trigger below an ignored directory",
			services: []skipService{
				{triggers: []types.Trigger{syncTrigger(".", "node_modules/")}},
				{triggers: []types.Trigger{{Path: "node_modules/pkg", Action: types.WatchActionRebuild}}},
			},
			skipped: []string{"node_modules/other", "node_modules/other/lib"},
			watched: []string{"node_modules", "node_modules/pkg", "node_modules/pkg/lib"},
		},
		{
			name:     "a watched file below an ignored directory",
			services: []skipService{{triggers: []types.Trigger{syncTrigger(".", "node_modules/"), {Path: "node_modules/pkg/package.json", Action: types.WatchActionRebuild}}}},
			skipped:  []string{"node_modules/other"},
			watched:  []string{"node_modules", "node_modules/pkg"},
		},
		{
			name:     "an exception inside an ignored directory",
			services: []skipService{{triggers: []types.Trigger{syncTrigger(".", "vendor/", "!vendor/keep")}}},
			skipped:  []string{"vendor/other", "vendor/keep2"},
			watched:  []string{"vendor", "vendor/keep", "vendor/keep/lib"},
		},
		{
			name:     "a wildcard exception inside an ignored directory",
			services: []skipService{{triggers: []types.Trigger{syncTrigger(".", "node_modules/", "!**/keep.js")}}},
			watched:  []string{"node_modules", "node_modules/pkg", "node_modules/pkg/lib"},
			skipped:  []string{".git"},
		},
		{
			name:     "an exception of another directory",
			services: []skipService{{triggers: []types.Trigger{syncTrigger(".", "node_modules/", "!src/keep")}}},
			skipped:  []string{"node_modules", "node_modules/pkg"},
			watched:  []string{"src", "src/keep"},
		},
		{
			name:     "only the content of a directory is ignored",
			services: []skipService{{triggers: []types.Trigger{syncTrigger(".", "node_modules/**")}}},
			skipped:  []string{"node_modules/pkg", "node_modules/pkg/lib"},
			watched:  []string{"node_modules"},
		},
		{
			name:     "dockerignore alone",
			services: []skipService{{dockerignore: "node_modules\n", triggers: []types.Trigger{syncTrigger(".")}}},
			skipped:  []string{"node_modules", "node_modules/pkg"},
			watched:  []string{"src"},
		},
		{
			name:     "dockerignore and trigger ignore add up",
			services: []skipService{{dockerignore: "node_modules\n", triggers: []types.Trigger{syncTrigger(".", "dist/")}}},
			skipped:  []string{"node_modules", "dist"},
			watched:  []string{"src"},
		},
		{
			name:     "dockerignore exception does not hold back the trigger ignore",
			services: []skipService{{dockerignore: "node_modules\n!node_modules/keep\n", triggers: []types.Trigger{syncTrigger(".", "node_modules/")}}},
			skipped:  []string{"node_modules", "node_modules/keep"},
			watched:  []string{"src"},
		},
		{
			name:     "dockerignore wildcard exception alone",
			services: []skipService{{dockerignore: "node_modules\n!**/keep.txt\n", triggers: []types.Trigger{syncTrigger(".")}}},
			skipped:  []string{".git"},
			watched:  []string{"node_modules", "node_modules/pkg"},
		},
		{
			name:     "dockerignore wildcard exception does not hold back the trigger ignore",
			services: []skipService{{dockerignore: "node_modules\n!**/keep.txt\n", triggers: []types.Trigger{syncTrigger(".", "node_modules/")}}},
			skipped:  []string{"node_modules", "node_modules/pkg"},
			watched:  []string{"src"},
		},
		// the rule's ignore always holds **/.git, whatever the .dockerignore says
		{
			name:     ".git re-included by the dockerignore is still ignored by the rule",
			services: []skipService{{dockerignore: "!**/.git\n", triggers: []types.Trigger{syncTrigger(".")}}},
			skipped:  []string{".git", "vendor/.git"},
			watched:  []string{".github"},
		},
		{
			name:     "dockerignore exception alone",
			services: []skipService{{dockerignore: "node_modules\n!node_modules/keep\n", triggers: []types.Trigger{syncTrigger(".")}}},
			skipped:  []string{"node_modules/other"},
			watched:  []string{"node_modules", "node_modules/keep"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			skip := ignoredByAllRules(rulesFor(t, root, tt.services...))
			for _, dir := range tt.skipped {
				assert.Assert(t, skip(filepath.Join(root, dir)), "%s should be left unwatched", dir)
			}
			for _, dir := range tt.watched {
				assert.Assert(t, !skip(filepath.Join(root, dir)), "%s should be watched", dir)
			}
		})
	}
}

// Leaving .git unwatched is only correct because the rules ignore it whatever
// the .dockerignore says.
func TestWatchRulesIgnoreGitReincludedByDockerignore(t *testing.T) {
	root := t.TempDir()
	rules := rulesFor(t, root, skipService{dockerignore: "!**/.git\n", triggers: []types.Trigger{syncTrigger(".")}})

	for _, path := range []string{".git", ".git/HEAD", "vendor/.git/objects/ab"} {
		assert.Assert(t, rules[0].Matches(watch.NewFileEvent(filepath.Join(root, filepath.FromSlash(path)))) == nil, path)
	}
}
