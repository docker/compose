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
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/planning"
)

func notFound() error { return errdefs.ErrNotFound.WithMessage("No such container") }

// A container removed since it was listed is already stopped, when the plan asks to ignore it
// (stop, restart and down do; recreating a container does not).
func TestExecutePlanStopOfAGoneContainerIsNotAnError(t *testing.T) {
	svc, apiClient, _ := newStartTestService(t)
	ctr := serviceContainer("web")
	apiClient.EXPECT().ContainerStop(gomock.Any(), ctr.ID, gomock.Any()).
		Return(client.ContainerStopResult{}, notFound())

	plan := &planning.Plan{}
	plan.AddNode(planning.Operation{Type: planning.OpStopContainer, ResourceID: "service:web:1", Cause: "stop requested", Container: &ctr, IgnoreGone: true}, "")

	err := svc.executePlan(t.Context(), &types.Project{Name: "prj"}, emptyObservedState("prj"), plan)
	assert.NilError(t, err)
}

// Without it, a stop that finds the container gone is reported, as before.
func TestExecutePlanStopOfAGoneContainerIsAnErrorWithoutIgnoreGone(t *testing.T) {
	svc, apiClient, _ := newStartTestService(t)
	ctr := serviceContainer("web")
	apiClient.EXPECT().ContainerStop(gomock.Any(), ctr.ID, gomock.Any()).
		Return(client.ContainerStopResult{}, notFound())

	plan := &planning.Plan{}
	plan.AddNode(planning.Operation{Type: planning.OpStopContainer, ResourceID: "service:web:1", Cause: "replaced by #1", Container: &ctr}, "")

	err := svc.executePlan(t.Context(), &types.Project{Name: "prj"}, emptyObservedState("prj"), plan)
	assert.Assert(t, errdefs.IsNotFound(err), "%v", err)
}

// Any other failure of the stop is still one.
func TestExecutePlanStopFailureIsStillAnError(t *testing.T) {
	svc, apiClient, _ := newStartTestService(t)
	ctr := serviceContainer("web")
	apiClient.EXPECT().ContainerStop(gomock.Any(), ctr.ID, gomock.Any()).
		Return(client.ContainerStopResult{}, errors.New("daemon error"))

	plan := &planning.Plan{}
	plan.AddNode(planning.Operation{Type: planning.OpStopContainer, ResourceID: "service:web:1", Cause: "stop requested", Container: &ctr}, "")

	err := svc.executePlan(t.Context(), &types.Project{Name: "prj"}, emptyObservedState("prj"), plan)
	assert.ErrorContains(t, err, "daemon error")
}

func restartPlan(ctr *container.Summary, service *types.ServiceConfig) *planning.Plan {
	plan := &planning.Plan{}
	restart := plan.AddNode(planning.Operation{Type: planning.OpRestartContainer, ResourceID: "service:web:1", Cause: "restart requested", Container: ctr, IgnoreGone: true}, "")
	if service != nil {
		plan.AddNode(planning.Operation{Type: planning.OpRunPostStart, ResourceID: "service:web:1", Cause: "post_start hooks", Service: service, Container: ctr}, "", restart)
	}
	return plan
}

// A container removed since it was listed has nothing left to restart, and its
// post_start hooks have no process to run in: neither is an error.
func TestExecutePlanRestartOfAGoneContainerIsNotAnError(t *testing.T) {
	svc, apiClient, _ := newStartTestService(t)
	ctr := serviceContainer("web")
	// no ExecCreate expectation: gomock fails the test if a hook still runs
	apiClient.EXPECT().ContainerRestart(gomock.Any(), ctr.ID, gomock.Any()).
		Return(client.ContainerRestartResult{}, notFound())

	service := &types.ServiceConfig{Name: "web", PostStart: []types.ServiceHook{{Command: types.ShellCommand{"warmup"}}}}
	err := svc.executePlan(t.Context(), &types.Project{Name: "prj"}, emptyObservedState("prj"), restartPlan(&ctr, service))
	assert.NilError(t, err)
}

// Any other failure of the restart is still one.
func TestExecutePlanRestartFailureIsStillAnError(t *testing.T) {
	svc, apiClient, _ := newStartTestService(t)
	ctr := serviceContainer("web")
	apiClient.EXPECT().ContainerRestart(gomock.Any(), ctr.ID, gomock.Any()).
		Return(client.ContainerRestartResult{}, errors.New("daemon error"))

	err := svc.executePlan(t.Context(), &types.Project{Name: "prj"}, emptyObservedState("prj"), restartPlan(&ctr, nil))
	assert.ErrorContains(t, err, "daemon error")
}
