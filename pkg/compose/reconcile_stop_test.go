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
)

func stopScopeOptions(services ...string) ReconcileOptions {
	options := defaultReconcileOptions()
	options.Scope = ScopeStop
	options.Services = services
	return options
}

func startedDependency(name string, deps ...string) types.ServiceConfig {
	dependsOn := types.DependsOnConfig{}
	for _, dep := range deps {
		dependsOn[dep] = types.ServiceDependency{Condition: types.ServiceConditionStarted, Required: true}
	}
	return serviceWithDeps(name, dependsOn)
}

func observedRunning(services ...string) *observedState {
	observed := emptyObserved()
	for _, service := range services {
		observed.Containers[service] = []observedContainer{observedServiceContainer(service, 1, container.StateRunning, "hash")}
	}
	return observed
}

// A service is stopped once the services depending on it are: the stop walks the
// dependencies in reverse, and nothing but the containers is planned.
func TestPlanStop_ReverseDependencyOrder(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"api": startedDependency("api", "db"),
			"web": startedDependency("web", "api"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "api", "web"), stopScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, stop requested
[1] -> #2 service:api:1, StopContainer, stop requested
[2] -> #3 service:db:1, StopContainer, stop requested
`)+"\n")
}

// Only the services asked for are stopped: their dependents stay as they are, and
// are not waited for.
func TestPlanStop_SelectedServicesWithoutTheirDependents(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"web": startedDependency("web", "db"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "web"), stopScopeOptions("db"), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, stop requested
`)+"\n")
}

// A service that is not stopped doesn't break the order between the ones that
// are: db waits for web, which depends on it through api, that is left alone.
func TestPlanStop_OrderHoldsAcrossAServiceThatIsNotStopped(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"api": startedDependency("api", "db"),
			"web": startedDependency("web", "api"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "api", "web"), stopScopeOptions("db", "web"), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, stop requested
[1] -> #2 service:db:1, StopContainer, stop requested
`)+"\n")
}

// The same holds when the service in the middle has nothing to stop.
func TestPlanStop_OrderHoldsAcrossAServiceWithoutContainer(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"api": startedDependency("api", "db"),
			"web": startedDependency("web", "api"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "web"), stopScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, stop requested
[1] -> #2 service:db:1, StopContainer, stop requested
`)+"\n")
}

// Every replica is stopped, the ones that already exited too (stopping them is
// what `compose stop` has always done), and the pre_stop hooks run first, after
// the dependents are stopped.
func TestPlanStop_ReplicasAndPreStopHooks(t *testing.T) {
	db := types.ServiceConfig{Name: "db"}
	db.PreStop = []types.ServiceHook{{Command: types.ShellCommand{"flush"}}}
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  db,
			"web": startedDependency("web", "db"),
		},
	}
	observed := observedRunning("web")
	observed.Containers["db"] = []observedContainer{
		observedServiceContainer("db", 1, container.StateRunning, "hash"),
		observedServiceContainer("db", 2, container.StateExited, "hash"),
	}

	plan, err := reconcile(t.Context(), project, observed, stopScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, stop requested
[1] -> #2 service:db:1, RunPreStop, pre_stop hooks
[2] -> #3 service:db:1, StopContainer, stop requested
[1] -> #4 service:db:2, RunPreStop, pre_stop hooks
[4] -> #5 service:db:2, StopContainer, stop requested
`)+"\n")
}

// The timeout of the command is the one of every stop.
func TestPlanStop_TimeoutIsThatOfTheCommand(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	timeout := 7 * time.Second
	options := stopScopeOptions()
	options.Timeout = &timeout

	plan, err := reconcile(t.Context(), project, observedRunning("db"), options, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, len(plan.Nodes), 1)
	assert.Equal(t, *plan.Nodes[0].Operation.Timeout, timeout)
}

// The plugin of a provider service is stopped once its containers (the relay it
// may have deployed) are, and after the dependents of the service.
func TestPlanStop_ProviderStopsAfterItsContainersAndDependents(t *testing.T) {
	database := types.ServiceConfig{Name: "database", Provider: &types.ServiceProviderConfig{Type: "awesomecloud"}}
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"database": database,
			"web":      startedDependency("web", "database"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("database", "web"), stopScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, stop requested
[1] -> #2 service:database:1, StopContainer, stop requested
[1,2] -> #3 provider:database, StopProvider, stop requested
`)+"\n")
}

// Without any container, a provider service still has its plugin stopped.
func TestPlanStop_ProviderWithoutContainer(t *testing.T) {
	database := types.ServiceConfig{Name: "database", Provider: &types.ServiceProviderConfig{Type: "awesomecloud"}}
	project := &types.Project{Name: "myproject", Services: types.Services{"database": database}}

	plan, err := reconcile(t.Context(), project, emptyObserved(), stopScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 provider:database, StopProvider, stop requested
`)+"\n")
}

// The stop plans no network, no volume, and no container creation or start.
func TestPlanStop_PlansNothingButStops(t *testing.T) {
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"default": {Name: "myproject_default"}},
		Volumes:  types.Volumes{"data": {Name: "myproject_data"}},
		Services: types.Services{"db": {Name: "db"}},
	}

	plan, err := reconcile(t.Context(), project, emptyObserved(), stopScopeOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), plan.String())
}

// A container removed since it was listed is already stopped: the stop tolerates it.
func TestPlanStop_ToleratesAGoneContainer(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}

	plan, err := reconcile(t.Context(), project, observedRunning("db"), stopScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, len(plan.Nodes), 1)
	assert.Assert(t, plan.Nodes[0].Operation.IgnoreGone)
}
