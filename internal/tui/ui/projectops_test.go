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

	"github.com/docker/compose/v5/internal/tui/client"
)

// up, stop and down run on the selected project without leaving the list: the
// same confirmation as in the cockpit, then the classic command in the viewer.
func TestTheProjectListRunsUpStopAndDownOnTheSelection(t *testing.T) {
	for key, tc := range map[string]struct {
		act   client.Action
		title string
	}{
		"U": {client.Action{Kind: client.OpUp}, "Start the blog project?"},
		"S": {client.Action{Kind: client.OpStop}, "Stop the blog project?"},
		"D": {client.Action{Kind: client.OpDown, Orphans: true}, "Stop and remove the blog project?"},
	} {
		t.Run(key, func(t *testing.T) {
			h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
			h.keysSeq("end", key) // the list is sorted: here first, running next, then by name: blog is last
			row, _ := h.m.proj.selected()
			assert.Equal(t, row.sum.Ref.Name, "blog")
			h.mustContain(tc.title)
			h.key("y") // typed ahead of the arming: ignored
			assert.Equal(t, len(h.fake.OutputCalls()), 0)
			h.send(armMsg{id: h.m.ov.cf.id})
			h.key("y")
			h.waitContain("exit 0")
			assert.DeepEqual(t, h.fake.OutputCalls(), []string{tc.act.CLI(row.sum.Ref)})
			assert.Equal(t, h.m.screen, scrProjects)
		})
	}
}

// up needs the compose file; stop and down work from the containers alone.
func TestUpNeedsTheComposeFileOfTheProject(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.fake.AddProject(client.ProjectSummary{Ref: client.Ref{Name: "zz-labels"}, Status: "running(1)", Running: 1}, client.Snapshot{Loaded: true}, nil)
	h.keysSeq("r", "/")
	h.typeText("zz-labels")
	h.keysSeq("enter", "U")
	h.settle()
	assert.Equal(t, h.m.ov.kind, ovNone)
	h.mustContain("needs its compose file")
	h.key("S")
	h.mustContain("Stop the zz-labels project?")
}

func TestTheProjectListActionsAreRefusedInReadOnlyMode(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, readOnly: true})
	h.key("D")
	assert.Equal(t, h.m.ov.kind, ovNone)
	h.mustContain("read-only mode")
}

// The rows do not move under an open confirmation: it names a project, and y
// must act on that one even if the engine's list has changed since.
func TestTheListDoesNotMoveUnderAnOpenConfirmation(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("end", "D") // blog
	h.mustContain("Stop and remove the blog project?")
	var rest []client.ProjectSummary
	for _, r := range h.m.proj.rows {
		if r.sum.Ref.Name != "blog" {
			rest = append(rest, r.sum)
		}
	}
	h.send(projectsMsg{list: rest})
	mailer := client.Ref{Name: "mailer", WorkingDir: "/srv/mailer", ConfigFiles: []string{"/srv/mailer/docker-compose.yml"}}
	h.send(resolvedMsg{ref: &mailer}) // the working directory is resolved late: its row goes first
	row, _ := h.m.proj.selected()
	assert.Equal(t, row.sum.Ref.Name, "blog")
	h.send(armMsg{id: h.m.ov.cf.id})
	h.key("y")
	h.waitContain("exit 0")
	assert.DeepEqual(t, h.fake.OutputCalls(), []string{client.Action{Kind: client.OpDown, Orphans: true}.CLI(row.sum.Ref)})
}
