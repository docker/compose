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
	"context"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/naming"
	compose "github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/utils"
)

func TestStopTimeout(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	api, cli := prepareMocks(mockCtrl)
	tested, err := NewComposeService(cli)
	assert.NilError(t, err)

	// the containers are listed to rebuild the project, then to observe the state
	// the stop plan starts from
	containers := client.ContainerListResult{
		Items: []container.Summary{
			testContainer("service1", "123", false),
			testContainer("service1", "456", false),
			testContainer("service2", "789", false),
		},
	}
	api.EXPECT().ContainerList(gomock.Any(), projectFilterListOpt(false)).Return(containers, nil)
	api.EXPECT().ContainerList(gomock.Any(), projectFilterListOpt(true)).Return(containers, nil)
	api.EXPECT().VolumeList(
		gomock.Any(),
		client.VolumeListOptions{
			Filters: naming.ProjectFilter(strings.ToLower(testProject)),
		}).
		Return(client.VolumeListResult{}, nil)
	api.EXPECT().NetworkList(gomock.Any(), client.NetworkListOptions{Filters: naming.ProjectFilter(strings.ToLower(testProject))}).
		Return(client.NetworkListResult{}, nil)

	timeout := 2 * time.Second
	stopConfig := client.ContainerStopOptions{Timeout: utils.DurationSecondToInt(&timeout)}
	api.EXPECT().ContainerStop(gomock.Any(), "123", stopConfig).Return(client.ContainerStopResult{}, nil)
	api.EXPECT().ContainerStop(gomock.Any(), "456", stopConfig).Return(client.ContainerStopResult{}, nil)
	api.EXPECT().ContainerStop(gomock.Any(), "789", stopConfig).Return(client.ContainerStopResult{}, nil)

	err = tested.Stop(t.Context(), strings.ToLower(testProject), compose.StopOptions{
		Timeout: &timeout,
	})
	assert.NilError(t, err)
}

// TestStop_ConcurrencyIsBoundedAcrossServices guards against the same
// per-service budget leak fixed on restart.go and down.go: InReverseDependencyOrder
// dispatches independent services concurrently, so a limiter created fresh
// inside stopContainers for each service visit would let each one spend its
// own maxConcurrency budget at the same time.
func TestStop_ConcurrencyIsBoundedAcrossServices(t *testing.T) {
	svc, apiClient := newTestService(t, WithMaxConcurrency(1))

	const numServices = 4
	project, containers := nIndependentServiceContainers(numServices)

	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).
		Return(client.ContainerListResult{Items: containers}, nil)

	tracker := &peakConcurrencyTracker{}
	apiClient.EXPECT().ContainerStop(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, string, client.ContainerStopOptions) (client.ContainerStopResult, error) {
			tracker.enter()
			time.Sleep(20 * time.Millisecond) // widen the window for a concurrency violation to show up
			tracker.leave()
			return client.ContainerStopResult{}, nil
		}).
		Times(numServices)

	err := svc.stop(t.Context(), "prj", compose.StopOptions{Project: project}, nil)
	assert.NilError(t, err)
	assert.Equal(t, tracker.Peak(), 1, "stop must never run more than maxConcurrency ContainerStop calls at once")
}
