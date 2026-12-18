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
	"sync"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/planning"
	"github.com/docker/compose/v5/internal/progress"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/mocks"
)

func TestToObservedContainer(t *testing.T) {
	c := container.Summary{
		ID:    "abc123",
		Names: []string{"/testProject-web-1"},
		State: container.StateRunning,
		Labels: map[string]string{
			api.ServiceLabel:           "web",
			api.ConfigHashLabel:        "sha256:aaa",
			api.ImageDigestLabel:       "sha256:bbb",
			api.ImageVolumeDigestLabel: "/data=sha256:ccc",
			api.ContainerNumberLabel:   "1",
			api.ProjectLabel:           "testproject",
		},
		NetworkSettings: &container.NetworkSettingsSummary{
			Networks: map[string]*network.EndpointSettings{
				"mynet": {NetworkID: "net123"},
			},
		},
	}

	oc := toObservedContainer(c)

	assert.Equal(t, oc.ID, "abc123")
	assert.Equal(t, oc.Name, "testProject-web-1")
	assert.Equal(t, oc.State, container.StateRunning)
	assert.Equal(t, oc.ConfigHash, "sha256:aaa")
	assert.Equal(t, oc.ImageDigest, "sha256:bbb")
	assert.Equal(t, oc.ImageVolumeDigest, "/data=sha256:ccc")
	assert.Equal(t, oc.Number, 1)
	assert.Equal(t, oc.ConnectedNetworks["mynet"], "net123")
	assert.Equal(t, oc.Summary.ID, "abc123")
}

func TestToObservedContainerNoNetworkSettings(t *testing.T) {
	c := container.Summary{
		ID:     "def456",
		Names:  []string{"/testProject-db-1"},
		State:  container.StateExited,
		Labels: map[string]string{},
	}

	oc := toObservedContainer(c)

	assert.Equal(t, oc.ID, "def456")
	assert.Equal(t, oc.Number, 0)
	assert.Equal(t, oc.ConfigHash, "")
	assert.Equal(t, oc.ImageDigest, "")
	assert.Equal(t, len(oc.ConnectedNetworks), 0)
}

func TestCollectObservedState(t *testing.T) {
	mockCtrl := gomock.NewController(t)

	apiClient := mocks.NewMockAPIClient(mockCtrl)
	cli := mocks.NewMockCli(mockCtrl)
	tested, err := NewComposeService(cli)
	assert.NilError(t, err)
	cli.EXPECT().Client().Return(apiClient).AnyTimes()

	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			// web declares a hook: the separate runner listing only fires
			// when some service declares pre_start at all
			"web": {Name: "web", PreStart: []types.PreStartHook{{}}},
			"db":  {Name: "db"},
		},
		Networks: types.Networks{
			"frontend": {Name: "myproject_frontend"},
		},
		Volumes: types.Volumes{
			"data": {Name: "myproject_data"},
		},
	}

	// Mock ContainerList
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{
		Items: []container.Summary{
			{
				ID:    "c1",
				Names: []string{"/myproject-web-1"},
				State: container.StateRunning,
				Labels: map[string]string{
					api.ServiceLabel:         "web",
					api.ProjectLabel:         "myproject",
					api.ConfigHashLabel:      "hash1",
					api.ContainerNumberLabel: "1",
					api.OneoffLabel:          "False",
				},
			},
			{
				ID:    "c2",
				Names: []string{"/myproject-db-1"},
				State: container.StateRunning,
				Labels: map[string]string{
					api.ServiceLabel:         "db",
					api.ProjectLabel:         "myproject",
					api.ConfigHashLabel:      "hash2",
					api.ContainerNumberLabel: "1",
					api.OneoffLabel:          "False",
				},
			},
			{
				ID:    "c3",
				Names: []string{"/myproject-old-1"},
				State: container.StateExited,
				Labels: map[string]string{
					api.ServiceLabel:         "old",
					api.ProjectLabel:         "myproject",
					api.ConfigHashLabel:      "hash3",
					api.ContainerNumberLabel: "1",
					api.OneoffLabel:          "False",
				},
			},
			{
				// RUNNING one-off: somebody's live `compose run` session —
				// deliberately dropped from the observed state (neither
				// reconciled as a service replica, nor listed as orphan, so
				// `up --remove-orphans` never kills it).
				ID:    "c4",
				Names: []string{"/myproject-web-run-1"},
				State: container.StateRunning,
				Labels: map[string]string{
					api.ServiceLabel: "web",
					api.ProjectLabel: "myproject",
					api.OneoffLabel:  "True",
				},
			},
		},
	}, nil)

	// Mock ContainerList for getHookContainers: hook runners carry no
	// ConfigHashLabel, so they are listed separately (see
	// collectObservedState) via a project+hook-label filter alone.
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{
		Items: []container.Summary{
			{
				// Stale lifecycle-hook runner (a previous run failed before
				// removing it): neither a replica (it has no container-number
				// label and must not read as number 0) nor a one-off —
				// classified apart so the reconciler can plan its purge.
				ID:    "c5",
				Names: []string{"/hook-runner"},
				State: container.StateExited,
				Labels: map[string]string{
					api.ServiceLabel: "web",
					api.ProjectLabel: "myproject",
					api.HookLabel:    "pre_start",
				},
			},
			{
				// Hook runner whose service left the model: nothing plans
				// purges for an unknown service, so it must keep flowing to
				// the orphan path --remove-orphans cleans.
				ID:    "c6",
				Names: []string{"/old-hook-runner"},
				State: container.StateExited,
				Labels: map[string]string{
					api.ServiceLabel: "old",
					api.ProjectLabel: "myproject",
					api.HookLabel:    "pre_start",
				},
			},
		},
	}, nil)

	// Mock NetworkList
	apiClient.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{
		Items: []network.Summary{
			{Network: network.Network{
				ID:   "net1",
				Name: "myproject_frontend",
				Labels: map[string]string{
					api.NetworkLabel:    "frontend",
					api.ProjectLabel:    "myproject",
					api.ConfigHashLabel: "nethash1",
				},
			}},
		},
	}, nil)

	// "nethash1" is not the hash of the declared network: its endpoints are looked up.
	apiClient.EXPECT().NetworkInspect(gomock.Any(), "net1", gomock.Any()).Return(client.NetworkInspectResult{}, nil)

	// Mock VolumeList
	apiClient.EXPECT().VolumeList(gomock.Any(), gomock.Any()).Return(client.VolumeListResult{
		Items: []volume.Volume{
			{
				Name:   "myproject_data",
				Driver: "local",
				Labels: map[string]string{
					api.VolumeLabel:     "data",
					api.ProjectLabel:    "myproject",
					api.ConfigHashLabel: "volhash1",
				},
			},
		},
	}, nil)

	state, err := tested.(*composeService).collectObservedState(t.Context(), project, ScopeCreate)
	assert.NilError(t, err)

	// Containers classified by service
	assert.Equal(t, len(state.Containers["web"]), 1)
	assert.Equal(t, state.Containers["web"][0].ID, "c1")
	assert.Equal(t, len(state.Containers["db"]), 1)
	assert.Equal(t, state.Containers["db"][0].ID, "c2")

	// The hook runner is classified apart — not a "web" replica (asserted
	// above: 1 replica), not an orphan
	assert.Equal(t, len(state.HookContainers["web"]), 1)
	assert.Equal(t, state.HookContainers["web"][0].ID, "c5")

	// Orphans: the model-absent service "old" — its replica AND its hook
	// runner (c6), which must not hide in HookContainers where nothing would
	// ever purge it. The running one-off c4 is absent everywhere — not in the
	// "web" bucket (asserted above: 1 replica), not an orphan: up leaves live
	// `compose run` sessions alone.
	assert.Equal(t, len(state.Orphans), 2)
	assert.Equal(t, state.Orphans[0].ID, "c3")
	assert.Equal(t, state.Orphans[1].ID, "c6")
	assert.Equal(t, len(state.HookContainers["old"]), 0)

	// Networks
	assert.Equal(t, len(state.Networks), 1)
	nw := state.Networks["frontend"][0]
	assert.Equal(t, nw.ID, "net1")
	assert.Equal(t, nw.Name, "myproject_frontend")
	assert.Equal(t, nw.ConfigHash, "nethash1")

	// Volumes
	assert.Equal(t, len(state.Volumes), 1)
	vol := state.Volumes["data"][0]
	assert.Equal(t, vol.Name, "myproject_data")
	assert.Equal(t, vol.Driver, "local")
	assert.Equal(t, vol.ConfigHash, "volhash1")
}

// TestCollectObservedState_ScopeStartSkipsNetworksAndVolumes is a regression
// test for a Copilot review finding on #14296: ScopeStart's planStartPhase
// never reads resolvedNetworks/resolvedVolumes (only reconcileNetworks/
// reconcileVolumes, which ScopeStart never runs, do), so querying them
// unconditionally gave `compose start` new daemon dependencies it never had
// (it only ever called getContainers) -- a problem
// for an authorization plugin permitting container list/start but denying
// network or volume listing. No NetworkList/VolumeList/NetworkInspect/
// VolumeInspect expectation is registered here: gomock fails the test if
// collectObservedState calls any of them under ScopeStart.
func TestCollectObservedState_ScopeStartSkipsNetworksAndVolumes(t *testing.T) {
	svc, apiClient := newTestService(t)
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"web": {Name: "web"}},
		Networks: types.Networks{"frontend": {Name: "myproject_frontend"}},
		Volumes:  types.Volumes{"data": {Name: "myproject_data"}},
	}
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{}, nil)

	state, err := svc.collectObservedState(t.Context(), project, ScopeStart)
	assert.NilError(t, err)
	assert.Equal(t, len(state.Networks), 0)
	assert.Equal(t, len(state.Volumes), 0)
}

// TestCollectObservedState_ScopeStartSkipsHookContainerQuery is a regression
// test for a second Copilot review finding in the same vein: hook-runner
// snapshots (mergeHookContainers/getHookContainers) are consumed exclusively
// by create-phase runner reconciliation (planPreStartHookRunners) -- the
// start phase's own RunPreStart never reads observed.HookContainers. Only
// one ContainerList expectation is registered (the default Times(1)):
// gomock fails the test if collectObservedState issues the extra
// getHookContainers listing under ScopeStart for a service declaring
// pre_start hooks.
func TestCollectObservedState_ScopeStartSkipsHookContainerQuery(t *testing.T) {
	svc, apiClient := newTestService(t)
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"web": {Name: "web", PreStart: []types.PreStartHook{{}}},
		},
	}
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{}, nil)

	state, err := svc.collectObservedState(t.Context(), project, ScopeStart)
	assert.NilError(t, err)
	assert.Equal(t, len(state.HookContainers["web"]), 0)
}

// TestCollectObservedState_LegacyHookRunnerNotDuplicated covers a runner
// created before the ConfigHashLabel exclusion existed (or by an older
// compose version): it still carries the label, so it matches getContainers'
// own filters and is present in BOTH ContainerList responses. It must be
// classified exactly once, or the reconciler would schedule two removals for
// the same ID (docker-agent review on #14221).
func TestCollectObservedState_LegacyHookRunnerNotDuplicated(t *testing.T) {
	svc, apiClient := newTestService(t)
	project := &types.Project{Name: "myproject", Services: types.Services{
		"web": {Name: "web", PreStart: []types.PreStartHook{{}}},
	}}

	legacyRunner := container.Summary{
		ID:    "legacy-hook-1",
		State: container.StateExited,
		Labels: map[string]string{
			api.ServiceLabel:    "web",
			api.ProjectLabel:    "myproject",
			api.HookLabel:       "pre_start",
			api.ConfigHashLabel: "stale-legacy-hash",
		},
	}
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{
		Items: []container.Summary{legacyRunner},
	}, nil)
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{
		Items: []container.Summary{legacyRunner},
	}, nil)
	apiClient.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{}, nil)
	apiClient.EXPECT().VolumeList(gomock.Any(), gomock.Any()).Return(client.VolumeListResult{}, nil)

	state, err := svc.collectObservedState(t.Context(), project, ScopeCreate)
	assert.NilError(t, err)
	assert.Equal(t, len(state.HookContainers["web"]), 1, "the legacy runner must be classified exactly once")
	assert.Equal(t, len(state.Containers["web"]), 0, "a hook runner must never be classified as a replica")
}

// TestCollectObservedState_AggregatesDuplicateLabels verifies that two live
// volumes (or networks) sharing the same compose label are both recorded, with
// no premature choice — the reconciler resolves the conflict later.
func TestCollectObservedState_AggregatesDuplicateLabels(t *testing.T) {
	svc, apiClient := newTestService(t)
	project := &types.Project{Name: "myproject", Volumes: types.Volumes{"data": {Name: "pgdata_v2"}}}

	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{}, nil)
	apiClient.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{}, nil)
	apiClient.EXPECT().VolumeList(gomock.Any(), gomock.Any()).Return(client.VolumeListResult{
		Items: []volume.Volume{
			{Name: "pgdata_v1", Labels: map[string]string{api.VolumeLabel: "data", api.ProjectLabel: "myproject", api.ConfigHashLabel: "old"}},
			{Name: "pgdata_v2", Labels: map[string]string{api.VolumeLabel: "data", api.ProjectLabel: "myproject", api.ConfigHashLabel: "new"}},
		},
	}, nil)

	state, err := svc.collectObservedState(t.Context(), project, ScopeCreate)
	assert.NilError(t, err)
	assert.Equal(t, len(state.Volumes["data"]), 2, "both label-sharing volumes must be recorded")
}

func TestSelectVolume(t *testing.T) {
	v1 := observedVolume{Name: "pgdata_v1", ConfigHash: "old"}
	v2 := observedVolume{Name: "pgdata_v2", ConfigHash: "new"}

	t.Run("empty", func(t *testing.T) {
		s := &observedState{Volumes: map[string][]observedVolume{}}
		_, _, ok := s.selectVolume("data", "pgdata_v2")
		assert.Assert(t, !ok)
	})
	t.Run("single", func(t *testing.T) {
		s := &observedState{Volumes: map[string][]observedVolume{"data": {v1}}}
		sel, orphans, ok := s.selectVolume("data", "pgdata_v2")
		assert.Assert(t, ok)
		assert.Equal(t, sel.Name, "pgdata_v1")
		assert.Equal(t, len(orphans), 0)
	})
	t.Run("prefers exact name match regardless of order", func(t *testing.T) {
		for _, order := range [][]observedVolume{{v1, v2}, {v2, v1}} {
			s := &observedState{Volumes: map[string][]observedVolume{"data": order}}
			sel, orphans, ok := s.selectVolume("data", "pgdata_v2")
			assert.Assert(t, ok)
			assert.Equal(t, sel.Name, "pgdata_v2")
			assert.Equal(t, len(orphans), 1)
			assert.Equal(t, orphans[0].Name, "pgdata_v1")
		}
	})
	t.Run("no name match picks lexicographically smallest, deterministically", func(t *testing.T) {
		for _, order := range [][]observedVolume{{v1, v2}, {v2, v1}} {
			s := &observedState{Volumes: map[string][]observedVolume{"data": order}}
			sel, orphans, ok := s.selectVolume("data", "pgdata_v3")
			assert.Assert(t, ok)
			assert.Equal(t, sel.Name, "pgdata_v1", "smallest name wins")
			assert.Equal(t, len(orphans), 1)
			assert.Equal(t, orphans[0].Name, "pgdata_v2")
		}
	})
}

func TestSelectNetwork(t *testing.T) {
	n1 := observedNetwork{ID: "net1", Name: "front_v1"}
	n2 := observedNetwork{ID: "net2", Name: "front_v2"}

	s := &observedState{Networks: map[string][]observedNetwork{"frontend": {n2, n1}}}
	sel, orphans, ok := s.selectNetwork("frontend", "front_v2")
	assert.Assert(t, ok)
	assert.Equal(t, sel.Name, "front_v2")
	assert.Equal(t, len(orphans), 1)
	assert.Equal(t, orphans[0].Name, "front_v1")
}

// collectByNameDiscovery mocks empty container/network/volume lists so that only
// the legacy by-name network/volume discovery is exercised.
func collectByNameDiscovery(t *testing.T, project *types.Project, inspect func(apiClient *mocks.MockAPIClient)) (*observedState, error) {
	t.Helper()
	svc, apiClient := newTestService(t)
	// hook-less projects: getHookContainers is gated off, only getContainers
	// lists (see mergeHookContainers)
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{}, nil)
	apiClient.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{}, nil)
	apiClient.EXPECT().VolumeList(gomock.Any(), gomock.Any()).Return(client.VolumeListResult{}, nil)
	inspect(apiClient)
	return svc.collectObservedState(t.Context(), project, ScopeCreate)
}

// TestCollectObservedState_LegacyNetworkMatchedByName verifies that a network
// matching a declared network by name but carrying no compose label is recorded
// as an unmanaged match with an empty ConfigHash, so the reconciler reuses it.
func TestCollectObservedState_LegacyNetworkMatchedByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Networks: types.Networks{"frontend": {Name: "myproject_frontend"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().NetworkInspect(gomock.Any(), "myproject_frontend", gomock.Any()).Return(client.NetworkInspectResult{
			Network: network.Inspect{Network: network.Network{ID: "net1", Name: "myproject_frontend"}},
		}, nil)
	})
	assert.NilError(t, err)
	matches, ok := state.Networks["frontend"]
	assert.Assert(t, ok && len(matches) == 1, "legacy network must be discovered by name")
	obs := matches[0]
	assert.Equal(t, obs.ID, "net1")
	assert.Equal(t, obs.Name, "myproject_frontend")
	assert.Equal(t, obs.ProjectName, "")
	assert.Equal(t, obs.ConfigHash, "", "unmanaged match must have an empty config hash")
}

// TestCollectObservedState_OwnedNetworkMissingKeyLabelKeepsHash verifies that a
// network owned by this project but missing the network-key label (e.g. written
// by an older Compose) keeps its config-hash, so genuine divergence is still
// detected rather than silently skipped.
func TestCollectObservedState_OwnedNetworkMissingKeyLabelKeepsHash(t *testing.T) {
	project := &types.Project{Name: "myproject", Networks: types.Networks{"frontend": {Name: "myproject_frontend"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().NetworkInspect(gomock.Any(), "myproject_frontend", gomock.Any()).Return(client.NetworkInspectResult{
			Network: network.Inspect{Network: network.Network{ID: "net1", Name: "myproject_frontend", Labels: map[string]string{
				api.ProjectLabel:    "myproject", // owned, but no NetworkLabel
				api.ConfigHashLabel: "realhash",
			}}},
		}, nil)
		// "realhash" diverges from the declared network: its endpoints are looked up too.
		apiClient.EXPECT().NetworkInspect(gomock.Any(), "net1", gomock.Any()).Return(client.NetworkInspectResult{}, nil)
	})
	assert.NilError(t, err)
	assert.Equal(t, state.Networks["frontend"][0].ConfigHash, "realhash")
}

// TestCollectObservedState_OwnedVolumeMissingKeyLabelKeepsHash is the volume
// counterpart of the network case above.
func TestCollectObservedState_OwnedVolumeMissingKeyLabelKeepsHash(t *testing.T) {
	project := &types.Project{Name: "myproject", Volumes: types.Volumes{"data": {Name: "myproject_data"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().VolumeInspect(gomock.Any(), "myproject_data", gomock.Any()).Return(client.VolumeInspectResult{
			Volume: volume.Volume{Name: "myproject_data", Labels: map[string]string{
				api.ProjectLabel:    "myproject", // owned, but no VolumeLabel
				api.ConfigHashLabel: "realhash",
			}},
		}, nil)
	})
	assert.NilError(t, err)
	assert.Equal(t, state.Volumes["data"][0].ConfigHash, "realhash")
}

// TestCollectObservedState_ForeignProjectNetworkMatchedByName verifies that a
// network owned by another project but matching the declared name is recorded
// with an empty ConfigHash (reused untouched) and keeps the foreign project name.
func TestCollectObservedState_ForeignProjectNetworkMatchedByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Networks: types.Networks{"frontend": {Name: "shared_net"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().NetworkInspect(gomock.Any(), "shared_net", gomock.Any()).Return(client.NetworkInspectResult{
			Network: network.Inspect{Network: network.Network{ID: "net9", Name: "shared_net", Labels: map[string]string{
				api.ProjectLabel:    "otherproject",
				api.ConfigHashLabel: "foreignhash",
			}}},
		}, nil)
	})
	assert.NilError(t, err)
	obs := state.Networks["frontend"][0]
	assert.Equal(t, obs.ProjectName, "otherproject")
	assert.Equal(t, obs.ConfigHash, "", "foreign network must not be treated as diverged")
}

// TestCollectObservedState_NetworkNotFoundByName verifies a declared network with
// no live counterpart is left absent so the reconciler schedules a create.
func TestCollectObservedState_NetworkNotFoundByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Networks: types.Networks{"frontend": {Name: "myproject_frontend"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().NetworkInspect(gomock.Any(), "myproject_frontend", gomock.Any()).Return(client.NetworkInspectResult{}, notFoundError{})
	})
	assert.NilError(t, err)
	_, ok := state.Networks["frontend"]
	assert.Assert(t, !ok, "absent network must not be in observed state")
}

// TestCollectObservedState_ExternalNetworkNotInspectedByName verifies external
// networks are excluded from the legacy by-name discovery (no NetworkInspect).
func TestCollectObservedState_ExternalNetworkNotInspectedByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Networks: types.Networks{"frontend": {Name: "ext_net", External: true}}}
	state, err := collectByNameDiscovery(t, project, func(_ *mocks.MockAPIClient) {})
	assert.NilError(t, err)
	_, ok := state.Networks["frontend"]
	assert.Assert(t, !ok)
}

// TestWarnUnmanagedNetworks verifies the legacy ownership warnings for networks
// reused by name, and silence for managed/external/absent networks.
func TestWarnUnmanagedNetworks(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Networks: types.Networks{
			"managed":  {Name: "myproject_managed"},
			"unlabel":  {Name: "unlabel_net"},
			"foreign":  {Name: "foreign_net"},
			"external": {Name: "ext_net", External: true},
			"tocreate": {Name: "myproject_tocreate"},
		},
	}
	observed := &observedState{
		Networks: map[string][]observedNetwork{
			"managed":  {{Name: "myproject_managed", ProjectName: "myproject", ConfigHash: "h"}},
			"unlabel":  {{Name: "unlabel_net", ProjectName: ""}},
			"foreign":  {{Name: "foreign_net", ProjectName: "otherproject"}},
			"external": {{Name: "ext_net"}},
		},
	}

	hook := logrustest.NewGlobal()
	warnUnmanagedNetworks(project, observed)

	var msgs []string
	for _, e := range hook.AllEntries() {
		assert.Equal(t, e.Level, logrus.WarnLevel)
		msgs = append(msgs, e.Message)
	}
	assert.Equal(t, len(msgs), 2, "expected exactly two warnings, got: %v", msgs)
	joined := strings.Join(msgs, "\n")
	assert.Assert(t, strings.Contains(joined, "a network with name unlabel_net exists but was not created by compose"), joined)
	assert.Assert(t, strings.Contains(joined, `a network with name foreign_net exists but was not created for project "myproject"`), joined)
}

// TestCollectObservedState_LegacyVolumeMatchedByName verifies that a volume that
// matches a declared volume by name but carries no compose label (pre-label
// Compose or manually created) is recorded as an unmanaged match with an empty
// ConfigHash, so the reconciler reuses it untouched.
func TestCollectObservedState_LegacyVolumeMatchedByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Volumes: types.Volumes{"data": {Name: "myproject_data"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().VolumeInspect(gomock.Any(), "myproject_data", gomock.Any()).Return(client.VolumeInspectResult{
			Volume: volume.Volume{Name: "myproject_data", Driver: "local"},
		}, nil)
	})
	assert.NilError(t, err)
	matches, ok := state.Volumes["data"]
	assert.Assert(t, ok && len(matches) == 1, "legacy volume must be discovered by name")
	obs := matches[0]
	assert.Equal(t, obs.Name, "myproject_data")
	assert.Equal(t, obs.ProjectName, "")
	assert.Equal(t, obs.ConfigHash, "", "unmanaged match must have an empty config hash")
}

// TestCollectObservedState_ForeignProjectVolumeMatchedByName verifies that a
// volume owned by another project but matching the declared name is recorded
// with an empty ConfigHash (reused untouched, never recreated) and keeps the
// foreign project name for the warning.
func TestCollectObservedState_ForeignProjectVolumeMatchedByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Volumes: types.Volumes{"data": {Name: "shared_data"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().VolumeInspect(gomock.Any(), "shared_data", gomock.Any()).Return(client.VolumeInspectResult{
			Volume: volume.Volume{Name: "shared_data", Driver: "local", Labels: map[string]string{
				api.ProjectLabel:    "otherproject",
				api.ConfigHashLabel: "foreignhash",
			}},
		}, nil)
	})
	assert.NilError(t, err)
	obs := state.Volumes["data"][0]
	assert.Equal(t, obs.ProjectName, "otherproject")
	assert.Equal(t, obs.ConfigHash, "", "foreign volume must not be treated as diverged")
}

// TestCollectObservedState_VolumeNotFoundByName verifies that a declared volume
// with no live counterpart is left absent so the reconciler schedules a create.
func TestCollectObservedState_VolumeNotFoundByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Volumes: types.Volumes{"data": {Name: "myproject_data"}}}
	state, err := collectByNameDiscovery(t, project, func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().VolumeInspect(gomock.Any(), "myproject_data", gomock.Any()).Return(client.VolumeInspectResult{}, notFoundError{})
	})
	assert.NilError(t, err)
	_, ok := state.Volumes["data"]
	assert.Assert(t, !ok, "absent volume must not be in observed state")
}

// TestCollectObservedState_ExternalVolumeNotInspectedByName verifies external
// volumes are not part of the legacy by-name discovery (no VolumeInspect call:
// gomock would fail on an unexpected call).
func TestCollectObservedState_ExternalVolumeNotInspectedByName(t *testing.T) {
	project := &types.Project{Name: "myproject", Volumes: types.Volumes{"data": {Name: "ext_data", External: true}}}
	state, err := collectByNameDiscovery(t, project, func(_ *mocks.MockAPIClient) {})
	assert.NilError(t, err)
	_, ok := state.Volumes["data"]
	assert.Assert(t, !ok)
}

// TestWarnUnmanagedVolumes verifies the legacy ownership warnings are preserved
// for volumes reused by name, and not emitted for managed or external volumes.
func TestWarnUnmanagedVolumes(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Volumes: types.Volumes{
			"managed":  {Name: "myproject_managed"},
			"unlabel":  {Name: "unlabel_data"},
			"foreign":  {Name: "foreign_data"},
			"external": {Name: "ext_data", External: true},
			"tocreate": {Name: "myproject_tocreate"},
		},
	}
	observed := &observedState{
		Volumes: map[string][]observedVolume{
			"managed":  {{Name: "myproject_managed", ProjectName: "myproject", ConfigHash: "h"}},
			"unlabel":  {{Name: "unlabel_data", ProjectName: ""}},
			"foreign":  {{Name: "foreign_data", ProjectName: "otherproject"}},
			"external": {{Name: "ext_data"}},
			// "tocreate" absent: will be created, no warning.
		},
	}

	hook := logrustest.NewGlobal()
	warnUnmanagedVolumes(project, observed)

	var msgs []string
	for _, e := range hook.AllEntries() {
		assert.Equal(t, e.Level, logrus.WarnLevel)
		msgs = append(msgs, e.Message)
	}
	assert.Equal(t, len(msgs), 2, "expected exactly two warnings, got: %v", msgs)
	joined := strings.Join(msgs, "\n")
	assert.Assert(t, strings.Contains(joined, `volume "unlabel_data" already exists but was not created by Docker Compose`), joined)
	assert.Assert(t, strings.Contains(joined, `volume "foreign_data" already exists but was created for project "otherproject"`), joined)
}

type capturingEvents struct {
	progress.Noop
	mu        sync.Mutex
	resources []api.Resource
}

func (c *capturingEvents) On(events ...api.Resource) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resources = append(c.resources, events...)
}

func TestEmitRunningEvents(t *testing.T) {
	runningWeb := observedContainer{ID: "c-web", Name: "p-web-1", State: container.StateRunning}
	runningDB := observedContainer{ID: "c-db", Name: "p-db-1", State: container.StateRunning}
	runningDisabled := observedContainer{ID: "c-misc", Name: "p-misc-1", State: container.StateRunning}
	exitedWeb := observedContainer{ID: "c-web-old", Name: "p-web-2", State: container.StateExited}

	t.Run("emits Running for active services not in plan", func(t *testing.T) {
		project := &types.Project{
			Services: types.Services{
				"web": {Name: "web"},
				"db":  {Name: "db"},
			},
		}
		observed := &observedState{
			Containers: map[string][]observedContainer{
				"web": {runningWeb},
				"db":  {runningDB},
			},
		}
		events := &capturingEvents{}

		emitRunningEvents(project, observed, &planning.Plan{}, events)

		assert.Equal(t, len(events.resources), 2)
		names := map[string]bool{}
		for _, r := range events.resources {
			names[r.ID] = true
			assert.Equal(t, r.Text, api.StatusRunning)
		}
		assert.Assert(t, names["Container p-web-1"])
		assert.Assert(t, names["Container p-db-1"])
	})

	t.Run("skips containers belonging to disabled services", func(t *testing.T) {
		// Reproduces issue 13882: `compose run --no-deps misc` leaves the
		// project with project.Services empty (misc moved to DisabledServices).
		// Running containers for disabled services must not be reported.
		project := &types.Project{
			Services: types.Services{},
			DisabledServices: types.Services{
				"misc": {Name: "misc"},
				"db":   {Name: "db"},
			},
		}
		observed := &observedState{
			Containers: map[string][]observedContainer{
				"misc": {runningDisabled},
				"db":   {runningDB},
			},
		}
		events := &capturingEvents{}

		emitRunningEvents(project, observed, &planning.Plan{}, events)

		assert.Equal(t, len(events.resources), 0)
	})

	t.Run("skips containers that have a plan operation", func(t *testing.T) {
		project := &types.Project{
			Services: types.Services{"web": {Name: "web"}},
		}
		observed := &observedState{
			Containers: map[string][]observedContainer{"web": {runningWeb}},
		}
		plan := &planning.Plan{}
		plan.AddNode(planning.Operation{
			Type:      planning.OpStopContainer,
			Container: &container.Summary{ID: runningWeb.ID},
		}, "")
		events := &capturingEvents{}

		emitRunningEvents(project, observed, plan, events)

		assert.Equal(t, len(events.resources), 0)
	})

	t.Run("skips non-running containers", func(t *testing.T) {
		project := &types.Project{
			Services: types.Services{"web": {Name: "web"}},
		}
		observed := &observedState{
			Containers: map[string][]observedContainer{"web": {exitedWeb}},
		}
		events := &capturingEvents{}

		emitRunningEvents(project, observed, &planning.Plan{}, events)

		assert.Equal(t, len(events.resources), 0)
	})
}

// A project narrowed to a selection of services (watch's rebuild) moves the
// others to DisabledServices: their containers are known to the project, so
// they must not be reported as orphans -- that would print the "Found orphan
// containers" warning on every rebuild, and let --remove-orphans remove live
// services. A container of a service absent from the model altogether still is.
func TestCollectObservedState_SelectionDoesNotMakeDisabledServicesOrphans(t *testing.T) {
	svc, apiClient := newTestService(t)
	project, err := (&types.Project{
		Name:     "myproject",
		Services: types.Services{"web": {Name: "web"}, "api": {Name: "api"}},
	}).WithSelectedServices([]string{"web"})
	assert.NilError(t, err)

	replica := func(id, service string) container.Summary {
		return container.Summary{
			ID:    id,
			Names: []string{"/myproject-" + service + "-1"},
			State: container.StateRunning,
			Labels: map[string]string{
				api.ServiceLabel:         service,
				api.ProjectLabel:         "myproject",
				api.ConfigHashLabel:      "hash-" + service,
				api.ContainerNumberLabel: "1",
				api.OneoffLabel:          "False",
			},
		}
	}
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{
		Items: []container.Summary{replica("c1", "web"), replica("c2", "api"), replica("c3", "removed")},
	}, nil)
	apiClient.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{}, nil)
	apiClient.EXPECT().VolumeList(gomock.Any(), gomock.Any()).Return(client.VolumeListResult{}, nil)

	state, err := svc.collectObservedState(t.Context(), project, ScopeCreateStart)
	assert.NilError(t, err)

	assert.Equal(t, len(state.Containers["web"]), 1)
	assert.Equal(t, len(state.Containers["api"]), 1, "the disabled service's container is observed as its own")
	assert.Equal(t, len(state.Orphans), 1)
	assert.Equal(t, state.Orphans[0].ID, "c3", "only the service absent from the model is an orphan")
}

// A run of a job is not a service replica: the project does not define its
// "service", so it reads as an orphan. up --remove-orphans sweeps the finished
// ones, the failures kept for postmortem, but must leave a run still going
// alone, like a live `compose run` session: a cron firing while the user
// deploys would otherwise be killed.
func TestCollectObservedState_RunningJobRunIsNotAnOrphan(t *testing.T) {
	svc, apiClient := newTestService(t)
	project := &types.Project{Name: "myproject", Services: types.Services{"web": {Name: "web"}}}

	jobRun := func(id string, state container.ContainerState) container.Summary {
		return container.Summary{
			ID:    id,
			Names: []string{"/job-myproject.backup-1-" + id},
			State: state,
			Labels: map[string]string{
				api.ServiceLabel:         "backup",
				api.ProjectLabel:         "myproject",
				api.ConfigHashLabel:      "hash-backup",
				api.ContainerNumberLabel: "1",
				api.OneoffLabel:          "False",
				jobContainerIDLabel:      "job-1",
			},
		}
	}
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{
		Items: []container.Summary{
			jobRun("running", container.StateRunning),
			jobRun("failed", container.StateExited),
		},
	}, nil)
	apiClient.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{}, nil)
	apiClient.EXPECT().VolumeList(gomock.Any(), gomock.Any()).Return(client.VolumeListResult{}, nil)

	state, err := svc.collectObservedState(t.Context(), project, ScopeCreateStart)
	assert.NilError(t, err)

	assert.Equal(t, len(state.Orphans), 1)
	assert.Equal(t, state.Orphans[0].ID, "failed", "the finished run is swept, the running one is left alone")
}

// collectDivergenceInspect runs the create-phase observation of a project with
// one "frontend" network, listed by the daemon with the given live name and
// config-hash, and returns the observed network. inspect registers the
// NetworkInspect expectations, if any: gomock fails on an unexpected call.
func collectDivergenceInspect(t *testing.T, desired types.NetworkConfig, liveName, liveHash string, inspect func(apiClient *mocks.MockAPIClient)) observedNetwork {
	t.Helper()
	svc, apiClient := newTestService(t)
	project := &types.Project{Name: "myproject", Networks: types.Networks{"frontend": desired}}
	apiClient.EXPECT().ContainerList(gomock.Any(), gomock.Any()).Return(client.ContainerListResult{}, nil)
	apiClient.EXPECT().NetworkList(gomock.Any(), gomock.Any()).Return(client.NetworkListResult{
		Items: []network.Summary{{Network: network.Network{
			ID:     "net1",
			Name:   liveName,
			Labels: map[string]string{api.NetworkLabel: "frontend", api.ProjectLabel: "myproject", api.ConfigHashLabel: liveHash},
		}}},
	}, nil)
	apiClient.EXPECT().VolumeList(gomock.Any(), gomock.Any()).Return(client.VolumeListResult{}, nil)
	if inspect != nil {
		inspect(apiClient)
	}

	state, err := svc.collectObservedState(t.Context(), project, ScopeCreate)
	assert.NilError(t, err)
	assert.Equal(t, len(state.Networks["frontend"]), 1)
	return state.Networks["frontend"][0]
}

// A network whose config-hash diverged is inspected, by ID, to learn which
// containers hold it: reconcile can't recreate it while a container it doesn't
// manage is attached.
func TestCollectObservedState_DivergedNetworkRecordsEndpoints(t *testing.T) {
	desired := types.NetworkConfig{Name: "myproject_frontend", Driver: "overlay"}
	obs := collectDivergenceInspect(t, desired, "myproject_frontend", "oldhash", func(apiClient *mocks.MockAPIClient) {
		apiClient.EXPECT().NetworkInspect(gomock.Any(), "net1", gomock.Any()).Return(client.NetworkInspectResult{
			Network: network.Inspect{
				Network:    network.Network{ID: "net1", Name: "myproject_frontend"},
				Containers: map[string]network.EndpointResource{"c1": {Name: "rvn-other"}},
			},
		}, nil)
	})
	assert.Equal(t, len(obs.Endpoints), 1)
	assert.Equal(t, obs.Endpoints["c1"].Name, "rvn-other")
}

// The steady state costs no extra daemon call: no NetworkInspect expectation is
// registered, so gomock fails the test if an up-to-date network is inspected.
func TestCollectObservedState_UpToDateNetworkIsNotInspected(t *testing.T) {
	desired := types.NetworkConfig{Name: "myproject_frontend", Driver: "overlay"}
	collectDivergenceInspect(t, desired, "myproject_frontend", mustNetworkHash(t, desired), nil)
}

// A rename never removes the live network, so its endpoints are not looked up.
func TestCollectObservedState_RenamedNetworkIsNotInspected(t *testing.T) {
	desired := types.NetworkConfig{Name: "myproject_frontend_v2", Driver: "overlay"}
	collectDivergenceInspect(t, desired, "myproject_frontend", "oldhash", nil)
}
