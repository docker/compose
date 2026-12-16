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
	"strings"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/planning"
	"github.com/docker/compose/v5/pkg/api"
)

func downScopeOptions(services ...string) ReconcileOptions {
	options := defaultReconcileOptions()
	options.Scope = ScopeDown
	options.Services = services
	return options
}

// orphanContainer is a container of the project that belongs to no service of it.
func orphanContainer(service string, number int) observedContainer {
	return observedServiceContainer(service, number, container.StateRunning, "hash")
}

// oneOffContainer is a finished `compose run` container of a service.
func oneOffContainer(service string) observedContainer {
	oc := observedServiceContainer(service, 1, container.StateExited, "hash")
	oc.Name = "myproject-" + service + "-run-1"
	oc.ID = oc.Name + "-id"
	oc.Summary.ID = oc.ID
	oc.Summary.Labels[api.OneoffLabel] = "True"
	return oc
}

// The containers of a service are removed once those of the services depending
// on it are gone: the teardown walks the dependencies in reverse, and plans
// nothing but the containers.
func TestPlanDown_ReverseDependencyOrder(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"api": startedDependency("api", "db"),
			"web": startedDependency("web", "api"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "api", "web"), downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, down requested
[1] -> #2 service:web:1, RemoveContainer, down requested
[2] -> #3 service:api:1, StopContainer, down requested
[3] -> #4 service:api:1, RemoveContainer, down requested
[4] -> #5 service:db:1, StopContainer, down requested
[5] -> #6 service:db:1, RemoveContainer, down requested
`)+"\n")
}

// Every stop and every removal of the teardown accepts a container that is gone
// already.
func TestPlanDown_AcceptsContainersThatAreGone(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	observed := observedRunning("db")
	observed.Orphans = []observedContainer{orphanContainer("old", 1)}
	options := downScopeOptions()
	options.RemoveOrphans = true

	plan, err := reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, len(plan.Nodes), 4)
	for _, node := range plan.Nodes {
		assert.Assert(t, node.Operation.IgnoreGone, "%s", node.Operation.Type)
	}
}

// A down asked for some services tears down those and the services depending on
// them, and leaves alone the ones they depend on, and the unrelated ones.
func TestPlanDown_SelectedServicesWithTheirDependents(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":    {Name: "db"},
			"api":   startedDependency("api", "db"),
			"web":   startedDependency("web", "api"),
			"cache": {Name: "cache"},
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "api", "web", "cache"), downScopeOptions("api"), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, down requested
[1] -> #2 service:web:1, RemoveContainer, down requested
[2] -> #3 service:api:1, StopContainer, down requested
[3] -> #4 service:api:1, RemoveContainer, down requested
`)+"\n")
}

// The order holds across a service that has no container: db still waits for
// web, that depends on it through api.
func TestPlanDown_OrderHoldsAcrossAServiceWithoutContainer(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"api": startedDependency("api", "db"),
			"web": startedDependency("web", "api"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "web"), downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, down requested
[1] -> #2 service:web:1, RemoveContainer, down requested
[2] -> #3 service:db:1, StopContainer, down requested
[3] -> #4 service:db:1, RemoveContainer, down requested
`)+"\n")
}

// Every replica is torn down, the ones that already exited too, the pre_stop
// hooks run first, and what is asked for goes to the removal and to the stop.
func TestPlanDown_ReplicasHooksTimeoutAndVolumes(t *testing.T) {
	db := types.ServiceConfig{Name: "db"}
	db.PreStop = []types.ServiceHook{{Command: types.ShellCommand{"flush"}}}
	project := &types.Project{Name: "myproject", Services: types.Services{"db": db}}
	observed := emptyObserved()
	observed.Containers["db"] = []observedContainer{
		observedServiceContainer("db", 1, container.StateRunning, "hash"),
		observedServiceContainer("db", 2, container.StateExited, "hash"),
	}
	timeout := 7 * time.Second
	options := downScopeOptions()
	options.Timeout = &timeout
	options.RemoveVolumes = true

	plan, err := reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RunPreStop, pre_stop hooks
[1] -> #2 service:db:1, StopContainer, down requested
[2] -> #3 service:db:1, RemoveContainer, down requested
[] -> #4 service:db:2, RunPreStop, pre_stop hooks
[4] -> #5 service:db:2, StopContainer, down requested
[5] -> #6 service:db:2, RemoveContainer, down requested
`)+"\n")
	for _, node := range plan.Nodes {
		switch node.Operation.Type {
		case planning.OpStopContainer:
			assert.Equal(t, *node.Operation.Timeout, timeout)
		case planning.OpRemoveContainer:
			assert.Assert(t, node.Operation.RemoveVolumes)
		}
	}
}

// Without -v, the anonymous volumes of the containers stay.
func TestPlanDown_KeepsVolumesUnlessAsked(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}

	plan, err := reconcile(t.Context(), project, observedRunning("db"), downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	for _, node := range plan.Nodes {
		assert.Assert(t, !node.Operation.RemoveVolumes)
	}
}

// The orphans are removed once the services are torn down, without their volumes,
// and only when they are asked for.
func TestPlanDown_OrphansComeAfterTheServices(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"web": startedDependency("web", "db"),
		},
	}
	observed := observedRunning("db", "web")
	observed.Orphans = []observedContainer{orphanContainer("old", 1)}
	options := downScopeOptions()
	options.RemoveVolumes = true

	plan, err := reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)
	assert.Equal(t, len(plan.Nodes), 4, "no orphan removed unless asked: %s", plan.String())

	options.RemoveOrphans = true
	plan, err = reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, down requested
[1] -> #2 service:web:1, RemoveContainer, down requested
[2] -> #3 service:db:1, StopContainer, down requested
[3] -> #4 service:db:1, RemoveContainer, down requested
[2,4] -> #5 orphan:myproject-old-1, StopContainer, orphaned container
[5] -> #6 orphan:myproject-old-1, RemoveContainer, orphaned container
`)+"\n")
	assert.Assert(t, !plan.Nodes[5].Operation.RemoveVolumes)
}

// A finished one-off of a service that is torn down is removed with the service,
// not a second time as an orphan; the one of a service that is left alone is an
// orphan, whatever the services asked for.
func TestPlanDown_OneOffsAreRemovedOnce(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":    {Name: "db"},
			"cache": {Name: "cache"},
		},
	}
	observed := emptyObserved()
	dbRun, cacheRun := oneOffContainer("db"), oneOffContainer("cache")
	observed.Containers["db"] = []observedContainer{dbRun}
	observed.Containers["cache"] = []observedContainer{cacheRun}
	observed.Orphans = []observedContainer{dbRun, cacheRun}
	options := downScopeOptions("db")
	options.RemoveOrphans = true

	plan, err := reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, down requested
[1] -> #2 service:db:1, RemoveContainer, down requested
[2] -> #3 orphan:myproject-cache-run-1, StopContainer, orphaned container
[3] -> #4 orphan:myproject-cache-run-1, RemoveContainer, orphaned container
`)+"\n")
}

// The plugin of a provider service goes down once its containers (the relay it
// may have deployed) are removed, and after the dependents of the service.
func TestPlanDown_ProviderGoesDownAfterItsContainersAndDependents(t *testing.T) {
	database := types.ServiceConfig{Name: "database", Provider: &types.ServiceProviderConfig{Type: "awesomecloud"}}
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"database": database,
			"web":      startedDependency("web", "database"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("database", "web"), downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, down requested
[1] -> #2 service:web:1, RemoveContainer, down requested
[2] -> #3 service:database:1, StopContainer, down requested
[3] -> #4 service:database:1, RemoveContainer, down requested
[2,4] -> #5 provider:database, DownProvider, down requested
`)+"\n")
}

// The orphans are removed once every service targeted is torn down, the plugin
// of a provider service included, as the walk of the services that preceded the
// plan completed before the orphans were looked at.
func TestPlanDown_OrphansWaitForTheProviderToGoDown(t *testing.T) {
	database := types.ServiceConfig{Name: "database", Provider: &types.ServiceProviderConfig{Type: "awesomecloud"}}
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"database": database,
			"web":      startedDependency("web", "database"),
		},
	}
	observed := observedRunning("database", "web")
	observed.Orphans = []observedContainer{orphanContainer("old", 1)}
	options := downScopeOptions()
	options.RemoveOrphans = true

	plan, err := reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, down requested
[1] -> #2 service:web:1, RemoveContainer, down requested
[2] -> #3 service:database:1, StopContainer, down requested
[3] -> #4 service:database:1, RemoveContainer, down requested
[2,4] -> #5 provider:database, DownProvider, down requested
[2,5] -> #6 orphan:myproject-old-1, StopContainer, orphaned container
[6] -> #7 orphan:myproject-old-1, RemoveContainer, orphaned container
`)+"\n")
}

// Without any container, a provider service still goes down.
func TestPlanDown_ProviderWithoutContainer(t *testing.T) {
	database := types.ServiceConfig{Name: "database", Provider: &types.ServiceProviderConfig{Type: "awesomecloud"}}
	project := &types.Project{Name: "myproject", Services: types.Services{"database": database}}

	plan, err := reconcile(t.Context(), project, emptyObserved(), downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 provider:database, DownProvider, down requested
`)+"\n")
}

// hookRunner is a pre_start hook container a failed run left behind.
func hookRunner(service string) observedContainer {
	oc := observedServiceContainer(service, 0, container.StateCreated, "")
	oc.Name = "myproject-" + service + "-pre_start-0"
	oc.ID = oc.Name + "-id"
	oc.Summary.ID = oc.ID
	oc.Summary.Labels[api.HookLabel] = preStartHookType
	return oc
}

// The pre_start hook containers a failed run retained are removed once every
// container of the teardown is gone, whether they belong to a service of the
// model or to one that left it. Removing one is best effort, with its volumes.
func TestPlanDown_RetainedHookContainersGoLast(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"api": startedDependency("api", "db"),
		},
	}
	observed := observedRunning("db", "api")
	observed.Orphans = []observedContainer{orphanContainer("gone", 2)}
	observed.HookContainers = map[string][]observedContainer{
		"db":   {hookRunner("db")},
		"gone": {hookRunner("gone")},
	}
	options := downScopeOptions()
	options.RemoveOrphans = true

	plan, err := reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:api:1, StopContainer, down requested
[1] -> #2 service:api:1, RemoveContainer, down requested
[2] -> #3 service:db:1, StopContainer, down requested
[3] -> #4 service:db:1, RemoveContainer, down requested
[2,4] -> #5 orphan:myproject-gone-2, StopContainer, orphaned container
[5] -> #6 orphan:myproject-gone-2, RemoveContainer, orphaned container
[2,4,6] -> #7 hook:myproject-db-pre_start-0, RemoveContainer, retained pre_start hook container
[2,4,6] -> #8 hook:myproject-gone-pre_start-0, RemoveContainer, retained pre_start hook container
`)+"\n")
	for _, node := range plan.Nodes[6:] {
		assert.Assert(t, node.Operation.BestEffort)
		assert.Assert(t, node.Operation.RemoveVolumes)
	}
}

// Hook containers are removed even when the teardown has no other container.
func TestPlanDown_RetainedHookContainersAlone(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	observed := emptyObserved()
	observed.HookContainers = map[string][]observedContainer{"db": {hookRunner("db")}}

	plan, err := reconcile(t.Context(), project, observed, downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 hook:myproject-db-pre_start-0, RemoveContainer, retained pre_start hook container
`)+"\n")
}

func liveNetwork(key, name string) []observedNetwork {
	return []observedNetwork{{ID: key + "-id", Name: name, ProjectName: "myproject"}}
}

// The networks of the project are removed once every container is gone, the
// hook containers included, in the order of their keys. Those the project does
// not own (external), the ones the engine does not have, and the ones that go
// by another name than the declared one are left alone. A relay link network
// goes with them.
func TestPlanDown_NetworksGoOnceTheContainersAre(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Networks: types.Networks{
			"front":    {Name: "myproject_front"},
			"back":     {Name: "myproject_back"},
			"shared":   {Name: "shared", External: true},
			"absent":   {Name: "myproject_absent"},
			"renamed":  {Name: "myproject_renamed"},
			"declared": {Name: "myproject_declared"},
		},
		Services: types.Services{"db": {Name: "db"}},
	}
	observed := observedRunning("db")
	observed.HookContainers = map[string][]observedContainer{"db": {hookRunner("db")}}
	observed.Networks = map[string][]observedNetwork{
		"front":    liveNetwork("front", "myproject_front"),
		"back":     liveNetwork("back", "myproject_back"),
		"shared":   liveNetwork("shared", "shared"),
		"renamed":  liveNetwork("renamed", "myproject_older"),
		"declared": append(liveNetwork("declared", "myproject_other"), liveNetwork("declared-too", "myproject_declared")...),
	}
	observed.LinkNetworks = []observedNetwork{{ID: "link-id", Name: "myproject_db_relay"}}

	plan, err := reconcile(t.Context(), project, observed, downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, down requested
[1] -> #2 service:db:1, RemoveContainer, down requested
[2] -> #3 hook:myproject-db-pre_start-0, RemoveContainer, retained pre_start hook container
[2,3] -> #4 network:back, RemoveNetwork, down requested
[2,3] -> #5 network:declared, RemoveNetwork, down requested
[2,3] -> #6 network:front, RemoveNetwork, down requested
[2,3] -> #7 network:myproject_db_relay, RemoveNetwork, down requested
`)+"\n")
	for _, node := range plan.Nodes[3:] {
		op := node.Operation
		assert.Assert(t, op.KeepInUse && op.Independent, "%s must keep a network in use and fail on its own", op.ResourceID)
		assert.Assert(t, op.ID != "", op.ResourceID)
	}
}

// A teardown limited to some services still removes the networks of the project:
// the ones containers of other services use are kept, and said so, when the
// removal runs.
func TestPlanDown_SelectedServicesStillRemoveTheNetworks(t *testing.T) {
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"default": {Name: "myproject_default"}},
		Services: types.Services{"db": {Name: "db"}, "cache": {Name: "cache"}},
	}
	observed := observedRunning("db", "cache")
	observed.Networks = map[string][]observedNetwork{"default": liveNetwork("default", "myproject_default")}

	plan, err := reconcile(t.Context(), project, observed, downScopeOptions("db"), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, down requested
[1] -> #2 service:db:1, RemoveContainer, down requested
[2] -> #3 network:default, RemoveNetwork, down requested
`)+"\n")
}

// The jobs the engine holds go once every container is gone, the retained hook
// containers included, each on its own.
func TestPlanDown_JobsGoOnceTheContainersAre(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	observed := observedRunning("db")
	observed.HookContainers = map[string][]observedContainer{"db": {hookRunner("db")}}
	observed.Jobs = []observedJob{{Name: "backup", Ref: "myproject.backup"}, {Name: "sync", Ref: "myproject.sync"}}

	plan, err := reconcile(t.Context(), project, observed, downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, down requested
[1] -> #2 service:db:1, RemoveContainer, down requested
[2] -> #3 hook:myproject-db-pre_start-0, RemoveContainer, retained pre_start hook container
[2,3] -> #4 job:backup, RemoveJob, down requested
[2,3] -> #5 job:sync, RemoveJob, down requested
`)+"\n")
	for _, node := range plan.Nodes[3:] {
		op := node.Operation
		assert.Assert(t, op.KeepInUse && op.Independent, "%s must tolerate a job gone and fail on its own", op.ResourceID)
		assert.Equal(t, op.ID, "myproject."+op.Name)
	}
}

// The images down is asked to remove go once the containers are: the tagged ones
// one by one, the dangling ones together as they have no name.
func TestPlanDown_ImagesGoOnceTheContainersAre(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	observed := observedRunning("db")
	observed.TaggedImages = []string{"myproject-db:latest", "repo/other:1"}
	observed.DanglingImages = []string{"sha256:aaa", "sha256:bbb"}

	plan, err := reconcile(t.Context(), project, observed, downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, down requested
[1] -> #2 service:db:1, RemoveContainer, down requested
[2] -> #3 image:myproject-db:latest, RemoveImage, down requested
[2] -> #4 image:repo/other:1, RemoveImage, down requested
[2] -> #5 images:dangling, RemoveDanglingImages, down requested
`)+"\n")
	assert.DeepEqual(t, plan.Nodes[4].Operation.Images, []string{"sha256:aaa", "sha256:bbb"})
	for _, node := range plan.Nodes[2:] {
		assert.Assert(t, node.Operation.Independent, node.Operation.ResourceID)
	}
}

// The named volumes down --volumes removes go once the containers are, each with
// the project it belongs to for the removal to check.
func TestPlanDown_VolumesGoOnceTheContainersAre(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	observed := observedRunning("db")
	observed.Volumes = map[string][]observedVolume{
		"data":   {{Name: "myproject_data", ProjectName: "myproject"}},
		"shared": {{Name: "shared", ProjectName: "other"}},
	}

	plan, err := reconcile(t.Context(), project, observed, downScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, down requested
[1] -> #2 service:db:1, RemoveContainer, down requested
[2] -> #3 volume:data, RemoveVolume, down requested
[2] -> #4 volume:shared, RemoveVolume, down requested
`)+"\n")
	assert.Equal(t, plan.Nodes[3].Operation.Owner, "other")
	for _, node := range plan.Nodes[2:] {
		assert.Assert(t, node.Operation.KeepInUse && node.Operation.Independent, node.Operation.ResourceID)
	}
}

// A resource the engine does not have is not planned: no network, no volume,
// nothing to create or start.
func TestPlanDown_PlansNothingButTheContainers(t *testing.T) {
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"default": {Name: "myproject_default"}},
		Volumes:  types.Volumes{"data": {Name: "myproject_data"}},
		Services: types.Services{"db": {Name: "db"}},
	}

	plan, err := reconcile(t.Context(), project, emptyObserved(), downScopeOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), plan.String())
}
