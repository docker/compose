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

package compose

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/planning"
	"github.com/docker/compose/v5/pkg/api"
)

// A recreate that was interrupted between the creation of the replacement and
// its final rename leaves it under the temporary <old id>_<name>. Nothing
// refers to that name afterwards, so the next up has to give the canonical one
// back (docker/compose#13611).

const tmpPrefix = "0123456789ab_"

func namedObservedContainer(id, name, hash string, state container.ContainerState) ObservedContainer {
	return ObservedContainer{
		ID: id, Name: name, Number: 1, State: state, ConfigHash: hash,
		Summary: container.Summary{
			ID: id, Names: []string{"/" + name}, State: state,
			Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
		},
	}
}

func tmpNameProject(containerName string) (*types.Project, types.ServiceConfig) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(1), ContainerName: containerName}
	return &types.Project{Name: "myproject", Services: types.Services{"web": svc}}, svc
}

func observedWeb(containers ...ObservedContainer) *ObservedState {
	return observedOf("myproject", map[string][]ObservedContainer{"web": containers})
}

func TestReconcileContainers_TemporaryNameRestoredWhenOldIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		containerName string
		canonical     string
		policy        string
	}{
		"default name":   {canonical: "myproject-web-1", policy: api.RecreateDiverged},
		"container_name": {containerName: "custom-web", canonical: "custom-web", policy: api.RecreateDiverged},
		"no recreate":    {canonical: "myproject-web-1", policy: api.RecreateNever}, // renaming is not recreating
	} {
		t.Run(name, func(t *testing.T) {
			project, svc := tmpNameProject(tc.containerName)
			hash := mustServiceHash(t, svc)
			observed := observedWeb(namedObservedContainer("c-new", tmpPrefix+tc.canonical, hash, container.StateRunning))
			opts := defaultReconcileOptions()
			opts.Recreate = tc.policy

			plan, err := reconcile(t.Context(), project, observed, opts, noPrompt)
			assert.NilError(t, err)

			assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, RenameContainer, restore canonical name
`)+"\n")
			op := plan.Nodes[0].Operation
			assert.Equal(t, op.Name, tc.canonical)
			assert.Equal(t, op.Container.ID, "c-new")
			assert.Equal(t, op.CreateNodeID, 0)
			// the canonical name may be held by a container Compose does not know of:
			// the rename must warn, not abort the plan
			assert.Assert(t, op.BestEffort)
		})
	}
}

func TestReconcileContainers_TemporaryNameRestoredAfterOldIsRemoved(t *testing.T) {
	project, svc := tmpNameProject("")
	hash := mustServiceHash(t, svc)
	observed := observedWeb(
		namedObservedContainer("c-new", tmpPrefix+"myproject-web-1", hash, container.StateCreated),
		namedObservedContainer("c-old", "myproject-web-1", "oldhash", container.StateRunning),
	)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// the old container, obsolete, is trimmed as a scale down and holds the
	// canonical name until then
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, scale down
[1] -> #2 service:web:1, RemoveContainer, scale down
[2] -> #3 service:web:1, RenameContainer, restore canonical name
`)+"\n")
	assert.Equal(t, plan.Nodes[2].Operation.Container.ID, "c-new")
}

func TestReconcileContainers_TemporaryNameNotRestoredWhenRecreated(t *testing.T) {
	project, svc := tmpNameProject("")
	hash := mustServiceHash(t, svc)

	for name, tc := range map[string]struct {
		hash   string
		policy string
	}{
		"force recreate":       {hash: hash, policy: api.RecreateForce},
		"configuration change": {hash: "oldhash", policy: api.RecreateDiverged},
	} {
		t.Run(name, func(t *testing.T) {
			observed := observedWeb(namedObservedContainer("c-new", tmpPrefix+"myproject-web-1", tc.hash, container.StateRunning))
			opts := defaultReconcileOptions()
			opts.Recreate = tc.policy
			plan, err := reconcile(t.Context(), project, observed, opts, noPrompt)
			assert.NilError(t, err)

			// the recreate gives its replacement the canonical name
			assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, CreateContainer, config changed (tmpName) [recreate:web:1]
[1] -> #2 service:web:1, StopContainer, replaced by #1 [recreate:web:1]
[2] -> #3 service:web:1, RemoveContainer, replaced by #1 [recreate:web:1]
[3] -> #4 service:web:1, RenameContainer, finalize recreate [recreate:web:1]
`)+"\n")
		})
	}
}

// The configuration went back to what the old container runs: that one is kept
// and the replacement, now obsolete, is trimmed.
func TestReconcileContainers_TemporaryNameNotRestoredWhenConfigReverted(t *testing.T) {
	project, svc := tmpNameProject("")
	hash := mustServiceHash(t, svc)
	observed := observedWeb(
		namedObservedContainer("c-new", tmpPrefix+"myproject-web-1", "otherhash", container.StateCreated),
		namedObservedContainer("c-old", "myproject-web-1", hash, container.StateRunning),
	)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, scale down
[1] -> #2 service:web:1, RemoveContainer, scale down
`)+"\n")
	assert.Equal(t, plan.Nodes[0].Operation.Container.ID, "c-new")
}

// Nothing is renamed while the canonical name is held by a container the plan
// keeps: the rename would fail, and a later up sorts it out.
func TestReconcileContainers_TemporaryNameNotRestoredWhenNameKept(t *testing.T) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(2)}
	project := &types.Project{Name: "myproject", Services: types.Services{"web": svc}}
	hash := mustServiceHash(t, svc)
	observed := observedWeb(
		namedObservedContainer("c-new", tmpPrefix+"myproject-web-1", hash, container.StateRunning),
		namedObservedContainer("c-old", "myproject-web-1", hash, container.StateRunning),
	)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), plan.String())
}

func TestIsRecreateTmpName(t *testing.T) {
	for name, tc := range map[string]struct {
		name string
		want bool
	}{
		"temporary name":        {name: "0123456789ab_myproject-web-1", want: true},
		"canonical name":        {name: "myproject-web-1", want: false},
		"prefix is not hex":     {name: "0123456789xy_myproject-web-1", want: false},
		"prefix is too short":   {name: "0123456789a_myproject-web-1", want: false},
		"prefix is too long":    {name: "0123456789abc_myproject-web-1", want: false},
		"another canonical":     {name: "0123456789ab_myproject-web-2", want: false},
		"no separator":          {name: "0123456789abXmyproject-web-1", want: false},
		"nothing but the entry": {name: "0123456789ab_", want: false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, isRecreateTmpName(tc.name, "myproject-web-1"), tc.want)
		})
	}
}

func TestExecRenameExistingContainer(t *testing.T) {
	ctr := namedObservedContainer("c-new", tmpPrefix+"myproject-web-1", "hash", container.StateRunning)
	rename := func(bestEffort bool) planning.Operation {
		return planning.Operation{
			Type:       planning.OpRenameContainer,
			ResourceID: "service:web:1",
			Cause:      "restore canonical name",
			Name:       "myproject-web-1",
			Service:    &types.ServiceConfig{Name: "web"},
			Container:  &ctr.Summary,
			BestEffort: bestEffort,
		}
	}
	conflict := fmt.Errorf("Conflict. The container name is already in use: %w", errdefs.ErrConflict)

	t.Run("renames the container and updates the live view", func(t *testing.T) {
		svc, apiClient := newTestService(t)
		apiClient.EXPECT().ContainerRename(gomock.Any(), "c-new", client.ContainerRenameOptions{NewName: "myproject-web-1"}).
			Return(client.ContainerRenameResult{}, nil)

		exec := svc.newPlanExecutor(&types.Project{Name: "myproject"}, observedWeb(ctr))
		plan := &planning.Plan{}
		plan.AddNode(rename(true), "")
		assert.NilError(t, exec.run(t.Context(), plan))
		assert.DeepEqual(t, exec.containersByService["web"][0].Names, []string{"/myproject-web-1"})
	})

	t.Run("a best effort rename that fails only warns", func(t *testing.T) {
		svc, apiClient := newTestService(t)
		apiClient.EXPECT().ContainerRename(gomock.Any(), "c-new", gomock.Any()).
			Return(client.ContainerRenameResult{}, conflict)

		exec := svc.newPlanExecutor(&types.Project{Name: "myproject"}, observedWeb(ctr))
		plan := &planning.Plan{}
		plan.AddNode(rename(true), "")
		assert.NilError(t, exec.run(t.Context(), plan))
		assert.DeepEqual(t, exec.containersByService["web"][0].Names, []string{"/" + tmpPrefix + "myproject-web-1"})
	})

	t.Run("a best effort rename that fails for another reason fails the plan", func(t *testing.T) {
		svc, apiClient := newTestService(t)
		apiClient.EXPECT().ContainerRename(gomock.Any(), "c-new", gomock.Any()).
			Return(client.ContainerRenameResult{}, errors.New("no such container"))

		exec := svc.newPlanExecutor(&types.Project{Name: "myproject"}, observedWeb(ctr))
		plan := &planning.Plan{}
		plan.AddNode(rename(true), "")
		assert.ErrorContains(t, exec.run(t.Context(), plan), "no such container")
	})

	t.Run("a rename that is not best effort fails the plan", func(t *testing.T) {
		svc, apiClient := newTestService(t)
		apiClient.EXPECT().ContainerRename(gomock.Any(), "c-new", gomock.Any()).
			Return(client.ContainerRenameResult{}, conflict)

		exec := svc.newPlanExecutor(&types.Project{Name: "myproject"}, observedWeb(ctr))
		plan := &planning.Plan{}
		plan.AddNode(rename(false), "")
		assert.ErrorContains(t, exec.run(t.Context(), plan), "already in use")
	})
}
