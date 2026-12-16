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
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/naming"
	"github.com/docker/compose/v5/pkg/api"
)

// actualNetworks (compose.go) indexes discovered networks by their
// NetworkLabel value to rebuild project.Networks when down runs without an
// explicit compose file. A relay-link network never carries that label —
// it is never one of the project's own declared networks — so folding it
// in the same way would corrupt the map with a bogus empty-key entry
// instead of a real one. It must be excluded, not merely fall through with
// an empty key.
func TestActualNetworksExcludesRelayLinkNetwork(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	apiMock, cli := prepareMocks(mockCtrl)
	tested, err := NewComposeService(cli)
	assert.NilError(t, err)
	svc := tested.(*composeService)

	apiMock.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{
		Items: []network.Summary{
			{Network: network.Network{
				Name:   "p_default",
				Labels: map[string]string{api.NetworkLabel: "default"},
			}},
			{Network: network.Network{
				Name:   "p_db_relay",
				Labels: map[string]string{api.ProjectLabel: "p", api.ServiceLabel: "db", api.RelayNetworkLabel: "true"},
			}},
		},
	}, nil)

	networks, err := svc.actualNetworks(t.Context(), "p")
	assert.NilError(t, err)
	assert.Equal(t, len(networks), 1)
	_, ok := networks["default"]
	assert.Assert(t, ok)
	_, ok = networks[""]
	assert.Assert(t, !ok, "the relay-link network must not fold into a bogus empty-key entry")
}

// A down removes every provider service's relay link network, the path relay
// container removal itself already takes generically (matched by ServiceLabel),
// but that the networks a project declares never cover, since this one is never
// one of project.Networks. The networks are looked up directly by label — never
// by walking project.Services and checking Provider, which a project
// reconstructed from live containers (docker compose down without an explicit
// compose file) never repopulates. Services carries no Provider info at all
// here, on purpose: this is exactly that reconstructed shape, and the cleanup
// must still find and remove the network.
func TestDownRemovesRelayLinkNetworks(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	apiMock, cli := prepareMocks(mockCtrl)
	tested, err := NewComposeService(cli)
	assert.NilError(t, err)
	svc := tested.(*composeService)

	project := &types.Project{
		Name: "p",
		Services: types.Services{
			"db":  {Name: "db"},
			"app": {Name: "app"},
		},
	}
	apiMock.EXPECT().NetworkList(gomock.Any(), client.NetworkListOptions{
		Filters: naming.ProjectFilter("p"),
	}).Return(client.NetworkListResult{}, nil)
	apiMock.EXPECT().NetworkList(gomock.Any(), client.NetworkListOptions{
		Filters: naming.ProjectFilter("p").Add("label", api.RelayNetworkLabel),
	}).Return(client.NetworkListResult{
		Items: []network.Summary{{Network: network.Network{ID: "net-1", Name: "p_db_relay"}}},
	}, nil)
	apiMock.EXPECT().NetworkInspect(gomock.Any(), "net-1", gomock.Any()).Return(client.NetworkInspectResult{}, nil)
	apiMock.EXPECT().NetworkRemove(gomock.Any(), "net-1", gomock.Any()).Return(client.NetworkRemoveResult{}, nil)

	observed := downObservedState(project, nil, nil)
	assert.NilError(t, svc.observeNetworks(t.Context(), "p", observed))
	assert.NilError(t, svc.observeLinkNetworks(t.Context(), "p", observed))
	assert.DeepEqual(t, observed.LinkNetworks, []observedNetwork{{ID: "net-1", Name: "p_db_relay", ProjectName: "p"}})

	plan, err := reconcile(t.Context(), project, observed, ReconcileOptions{Scope: ScopeDown}, noPrompt)
	assert.NilError(t, err)
	assert.NilError(t, svc.newPlanExecutor(project, observed).run(t.Context(), plan))
}

// A failing lookup is returned as it is: down goes on with the rest of its
// cleanup, and returns it once that is done.
func TestObserveLinkNetworksListError(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	apiMock, cli := prepareMocks(mockCtrl)
	tested, err := NewComposeService(cli)
	assert.NilError(t, err)
	svc := tested.(*composeService)

	apiMock.EXPECT().NetworkList(gomock.Any(), gomock.Any()).
		Return(client.NetworkListResult{}, errors.New("daemon unavailable"))

	err = svc.observeLinkNetworks(t.Context(), "p", emptyObservedState("p"))
	assert.ErrorContains(t, err, "daemon unavailable")
}

// A network whose relay container removal hasn't been reflected by the
// daemon's async disconnect yet must be left in place, not fail the whole
// down — a later down retries and finds it gone.
func TestRemoveRelayLinkNetworkToleratesStillInUse(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	apiMock, cli := prepareMocks(mockCtrl)
	tested, err := NewComposeService(cli)
	assert.NilError(t, err)

	apiMock.EXPECT().NetworkInspect(gomock.Any(), "net-1", gomock.Any()).Return(client.NetworkInspectResult{}, nil)
	apiMock.EXPECT().NetworkRemove(gomock.Any(), "net-1", gomock.Any()).
		Return(client.NetworkRemoveResult{}, conflictError{})

	assert.NilError(t, removeNetworks(t, tested.(*composeService), observedNetwork{ID: "net-1", Name: "p_db_relay"}))
}
