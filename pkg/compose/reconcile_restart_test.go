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

func restartScopeOptions() ReconcileOptions {
	options := defaultReconcileOptions()
	options.Scope = ScopeRestart
	return options
}

func dependency(name, condition string, deps ...string) types.ServiceConfig {
	dependsOn := types.DependsOnConfig{}
	for _, dep := range deps {
		dependsOn[dep] = types.ServiceDependency{Condition: condition, Restart: true, Required: true}
	}
	return serviceWithDeps(name, dependsOn)
}

// A service is restarted once the services it depends on are: the dependency
// order of a start, and nothing but the containers is planned.
func TestPlanRestart_DependencyOrder(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"api": dependency("api", types.ServiceConditionStarted, "db"),
			"web": dependency("web", types.ServiceConditionStarted, "api"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "api", "web"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
[1] -> #2 service:api:1, RestartContainer, restart requested [restart:api:1] {start}
[2] -> #3 service:web:1, RestartContainer, restart requested [restart:web:1] {start}
`)+"\n")
}

// A condition other than service_started is awaited again before the dependent is
// restarted: the dependency was just restarted, and is not healthy until it says so.
func TestPlanRestart_WaitsForTheConditionOfADependency(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"web": dependency("web", types.ServiceConditionHealthy, "db"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "web"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
[1] -> #2 wait:db:service_healthy, WaitCondition, depends_on condition {start}
[2] -> #3 service:web:1, RestartContainer, restart requested [restart:web:1] {start}
`)+"\n")
}

// The dependent waits for every replica of its dependency, and the condition is
// awaited even when the dependent has no container to restart.
func TestPlanRestart_DependentWaitsForEveryReplica(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"web": dependency("web", types.ServiceConditionHealthy, "db"),
		},
	}
	observed := emptyObserved()
	observed.Containers["db"] = []observedContainer{
		observedServiceContainer("db", 2, container.StateRunning, "hash"),
		observedServiceContainer("db", 1, container.StateRunning, "hash"),
	}

	plan, err := reconcile(t.Context(), project, observed, restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
[] -> #2 service:db:2, RestartContainer, restart requested [restart:db:2] {start}
[1,2] -> #3 wait:db:service_healthy, WaitCondition, depends_on condition {start}
`)+"\n")
}

// The pre_stop hooks run before the restart, the post_start hooks after it, for
// each replica.
func TestPlanRestart_HooksAroundTheRestart(t *testing.T) {
	web := types.ServiceConfig{Name: "web"}
	web.PreStop = []types.ServiceHook{{Command: types.ShellCommand{"quiesce"}}}
	web.PostStart = []types.ServiceHook{{Command: types.ShellCommand{"warmup"}}}
	project := &types.Project{Name: "myproject", Services: types.Services{"web": web}}

	plan, err := reconcile(t.Context(), project, observedRunning("web"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, RunPreStop, pre_stop hooks [restart:web:1] {start}
[1] -> #2 service:web:1, RestartContainer, restart requested [restart:web:1] {start}
[2] -> #3 service:web:1, RunPostStart, post_start hooks {start}
`)+"\n")
	for _, node := range plan.Nodes {
		assert.Equal(t, node.Phase, planning.PhaseStart, "%s", node.Operation.Type)
	}
}

// A dependent is restarted once the post_start hooks of its dependency have run.
func TestPlanRestart_DependentFollowsTheHooksOfItsDependency(t *testing.T) {
	db := types.ServiceConfig{Name: "db"}
	db.PostStart = []types.ServiceHook{{Command: types.ShellCommand{"warmup"}}}
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  db,
			"web": dependency("web", types.ServiceConditionStarted, "db"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "web"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
[1] -> #2 service:db:1, RunPostStart, post_start hooks {start}
[2] -> #3 service:web:1, RestartContainer, restart requested [restart:web:1] {start}
`)+"\n")
}

// A service without container is a link of the chain, not its end: what depends
// on it is still restarted after what it depends on.
func TestPlanRestart_DependencyChainThroughAServiceWithoutContainer(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"c": {Name: "c"},
			"b": dependency("b", types.ServiceConditionStarted, "c"),
			"a": dependency("a", types.ServiceConditionStarted, "b"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("a", "c"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:c:1, RestartContainer, restart requested [restart:c:1] {start}
[1] -> #2 service:a:1, RestartContainer, restart requested [restart:a:1] {start}
`)+"\n")
}

// The pre_stop hooks of a dependent run once its dependency is restarted, like
// the restart itself: they are not a root of the plan.
func TestPlanRestart_PreStopOfDependentWaitsForItsDependency(t *testing.T) {
	web := dependency("web", types.ServiceConditionStarted, "db")
	web.PreStop = []types.ServiceHook{{Command: types.ShellCommand{"quiesce"}}}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"db": {Name: "db"}, "web": web},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("db", "web"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
[1] -> #2 service:web:1, RunPreStop, pre_stop hooks [restart:web:1] {start}
[2] -> #3 service:web:1, RestartContainer, restart requested [restart:web:1] {start}
`)+"\n")
}

// A relay stands in for a service but is a shell-less binary: it is restarted
// without hooks, which have no process to act on.
func TestPlanRestart_RelayHasNoHooks(t *testing.T) {
	db := types.ServiceConfig{Name: "db"}
	db.PreStop = []types.ServiceHook{{Command: types.ShellCommand{"quiesce"}}}
	db.PostStart = []types.ServiceHook{{Command: types.ShellCommand{"warmup"}}}
	project := &types.Project{Name: "myproject", Services: types.Services{"db": db}}
	observed := observedRunning("db")
	observed.Containers["db"][0].Summary.Labels[api.RelayLabel] = "abc123"

	plan, err := reconcile(t.Context(), project, observed, restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
`)+"\n")
}

// A service that is not running is restarted too: that starts it.
func TestPlanRestart_RestartsStoppedContainers(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	observed := emptyObserved()
	observed.Containers["db"] = []observedContainer{observedServiceContainer("db", 1, container.StateExited, "hash")}

	plan, err := reconcile(t.Context(), project, observed, restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
`)+"\n")
}

// The timeout of the command is the one of every restart.
func TestPlanRestart_TimeoutIsThatOfTheCommand(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	timeout := 7 * time.Second
	options := restartScopeOptions()
	options.Timeout = &timeout

	plan, err := reconcile(t.Context(), project, observedRunning("db"), options, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, len(plan.Nodes), 1)
	assert.Equal(t, *plan.Nodes[0].Operation.Timeout, timeout)
}

// The restart plans no network, no volume, and no container creation or start,
// and nothing at all when there is no container.
func TestPlanRestart_PlansNothingButRestarts(t *testing.T) {
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"default": {Name: "myproject_default"}},
		Volumes:  types.Volumes{"data": {Name: "myproject_data"}},
		Services: types.Services{"db": {Name: "db"}},
	}

	plan, err := reconcile(t.Context(), project, emptyObserved(), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), plan.String())
}

// The replicas of a service are restarted independently of one another.
func TestPlanRestart_ReplicasAreIndependent(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}
	observed := emptyObserved()
	observed.Containers["db"] = []observedContainer{
		observedServiceContainer("db", 2, container.StateRunning, "hash"),
		observedServiceContainer("db", 1, container.StateRunning, "hash"),
	}

	plan, err := reconcile(t.Context(), project, observed, restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, RestartContainer, restart requested [restart:db:1] {start}
[] -> #2 service:db:2, RestartContainer, restart requested [restart:db:2] {start}
`)+"\n")
}

// A service whose dependency has no container is restarted without waiting for
// it: there is nothing to order it after.
func TestPlanRestart_DependencyWithoutContainer(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db":  {Name: "db"},
			"web": dependency("web", types.ServiceConditionStarted, "db"),
		},
	}

	plan, err := reconcile(t.Context(), project, observedRunning("web"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, RestartContainer, restart requested [restart:web:1] {start}
`)+"\n")
}

// A container removed since it was listed has nothing left to restart: the restart tolerates it.
func TestPlanRestart_ToleratesAGoneContainer(t *testing.T) {
	project := &types.Project{Name: "myproject", Services: types.Services{"db": {Name: "db"}}}

	plan, err := reconcile(t.Context(), project, observedRunning("db"), restartScopeOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, len(plan.Nodes), 1)
	assert.Assert(t, plan.Nodes[0].Operation.IgnoreGone)
}
