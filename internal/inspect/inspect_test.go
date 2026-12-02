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

package inspect

import (
	"context"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/engine"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/mocks"
)

// fakeBackend serves canned containers and records how it was asked for them.
type fakeBackend struct {
	apiClient client.APIClient
	listed    []container.Summary

	oneOff   engine.OneOff
	all      bool
	services []string
	index    int
}

func (f *fakeBackend) ContainerAPI() client.ContainerAPIClient { return f.apiClient }
func (f *fakeBackend) VolumeAPI() client.VolumeAPIClient       { return f.apiClient }
func (f *fakeBackend) SystemAPI() client.SystemAPIClient       { return f.apiClient }
func (f *fakeBackend) MaxConcurrency() int                     { return 2 }

func (f *fakeBackend) Containers(_ context.Context, _ string, oneOff engine.OneOff, all bool, services ...string) ([]container.Summary, error) {
	f.oneOff, f.all, f.services = oneOff, all, services
	return f.listed, nil
}

func (f *fakeBackend) SpecifiedContainer(_ context.Context, _ string, oneOff engine.OneOff, all bool, serviceName string, index int) (container.Summary, error) {
	f.oneOff, f.all, f.services, f.index = oneOff, all, []string{serviceName}, index
	return f.listed[0], nil
}

func summary(service, id string) container.Summary {
	return container.Summary{
		ID:     id,
		Names:  []string{"/" + id},
		Labels: map[string]string{api.ServiceLabel: service},
	}
}

func TestPsOneOffContainersOnlyWithAll(t *testing.T) {
	for _, all := range []bool{false, true} {
		ctrl := gomock.NewController(t)
		apiClient := mocks.NewMockAPIClient(ctrl)
		apiClient.EXPECT().ContainerInspect(gomock.Any(), "web1", gomock.Any()).Return(client.ContainerInspectResult{}, nil)
		backend := &fakeBackend{apiClient: apiClient, listed: []container.Summary{summary("web", "web1")}}

		got, err := New(backend).Ps(t.Context(), "proj", api.PsOptions{All: all})

		assert.NilError(t, err)
		assert.Equal(t, len(got), 1)
		assert.Equal(t, got[0].Service, "web")
		assert.Equal(t, backend.all, all)
		if all {
			assert.Equal(t, backend.oneOff, engine.OneOffInclude)
		} else {
			assert.Equal(t, backend.oneOff, engine.OneOffExclude)
		}
	}
}

func TestPsKeepsTheRequestedServices(t *testing.T) {
	ctrl := gomock.NewController(t)
	apiClient := mocks.NewMockAPIClient(ctrl)
	apiClient.EXPECT().ContainerInspect(gomock.Any(), "db1", gomock.Any()).Return(client.ContainerInspectResult{}, nil)
	backend := &fakeBackend{apiClient: apiClient, listed: []container.Summary{summary("web", "web1"), summary("db", "db1")}}

	got, err := New(backend).Ps(t.Context(), "proj", api.PsOptions{Services: []string{"db"}})

	assert.NilError(t, err)
	assert.Equal(t, len(got), 1)
	assert.Equal(t, got[0].ID, "db1")
}

// TestPsInspectsOnlyWhatTheListLacks: the list has no exit code, and no health
// before API 1.52.
func TestPsInspectsOnlyWhatTheListLacks(t *testing.T) {
	testCases := []struct {
		name       string
		state      container.ContainerState
		health     *container.HealthSummary
		inspected  *container.State
		wantHealth container.HealthStatus
		wantExit   int
	}{
		{
			name:       "running with a healthcheck",
			state:      container.StateRunning,
			health:     &container.HealthSummary{Status: container.Healthy},
			wantHealth: container.Healthy,
		},
		{
			name:   "running without a healthcheck",
			state:  container.StateRunning,
			health: &container.HealthSummary{Status: container.NoHealthcheck},
		},
		{
			name:   "paused, its health is not reported",
			state:  container.StatePaused,
			health: &container.HealthSummary{Status: container.Unhealthy},
		},
		{
			name:   "created",
			state:  container.StateCreated,
			health: &container.HealthSummary{Status: container.NoHealthcheck},
		},
		{
			name:      "exited",
			state:     container.StateExited,
			health:    &container.HealthSummary{Status: container.Unhealthy},
			inspected: &container.State{Status: container.StateExited, ExitCode: 3},
			wantExit:  3,
		},
		{
			name:      "dead",
			state:     container.StateDead,
			health:    &container.HealthSummary{Status: container.NoHealthcheck},
			inspected: &container.State{Status: container.StateDead, ExitCode: 137},
			wantExit:  137,
		},
		{
			name:       "running, no health in the list",
			state:      container.StateRunning,
			inspected:  &container.State{Status: container.StateRunning, Health: &container.Health{Status: container.Starting}},
			wantHealth: container.Starting,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			apiClient := mocks.NewMockAPIClient(gomock.NewController(t))
			if tc.inspected != nil {
				apiClient.EXPECT().ContainerInspect(gomock.Any(), "web1", gomock.Any()).
					Return(client.ContainerInspectResult{Container: container.InspectResponse{State: tc.inspected}}, nil)
			}
			web := summary("web", "web1")
			web.State, web.Health = tc.state, tc.health
			backend := &fakeBackend{apiClient: apiClient, listed: []container.Summary{web}}

			got, err := New(backend).Ps(t.Context(), "proj", api.PsOptions{All: true})

			assert.NilError(t, err)
			assert.Equal(t, len(got), 1)
			assert.Equal(t, got[0].Health, tc.wantHealth)
			assert.Equal(t, got[0].ExitCode, tc.wantExit)
		})
	}
}

func TestPortsAsksForTheReplica(t *testing.T) {
	backend := &fakeBackend{listed: []container.Summary{summary("web", "web2")}}

	_, err := New(backend).Ports(t.Context(), "proj", "web", 0, api.PortOptions{Index: 2})

	assert.NilError(t, err)
	assert.DeepEqual(t, backend.services, []string{"web"})
	assert.Equal(t, backend.index, 2)
	assert.Equal(t, backend.oneOff, engine.OneOffInclude)
	assert.Equal(t, backend.all, false)
}

// TestPortsSkipsExposedButUnpublishedPorts: a port the image exposes without
// publishing it has no public port to print. It is neither listed nor found,
// as with `docker port`, and the error does not claim to list it as a mapping.
func TestPortsSkipsExposedButUnpublishedPorts(t *testing.T) {
	db := summary("db", "db1")
	db.Ports = []container.PortSummary{{PrivatePort: 6379, Type: "tcp"}}
	backend := &fakeBackend{listed: []container.Summary{db}}

	got, err := New(backend).Ports(t.Context(), "proj", "db", 0, api.PortOptions{})
	assert.NilError(t, err)
	assert.Equal(t, len(got), 0)

	_, err = New(backend).Ports(t.Context(), "proj", "db", 6379, api.PortOptions{Protocol: "tcp"})
	assert.Error(t, err, "no port 6379/tcp for container db1")
}
