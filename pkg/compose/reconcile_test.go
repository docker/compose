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
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/confighash"
	"github.com/docker/compose/v5/internal/planning"
	"github.com/docker/compose/v5/pkg/api"
)

// noPrompt is a Prompt that should never be called in tests that don't expect it.
func noPrompt(_ context.Context, msg string, _ bool) (bool, error) {
	panic("unexpected prompt call: " + msg)
}

// yesPrompt confirms every prompt (equivalent to `--yes`).
func yesPrompt(_ context.Context, _ string, _ bool) (bool, error) {
	return true, nil
}

// declinePrompt rejects every prompt (the default answer for a non-interactive
// session with no input).
func declinePrompt(_ context.Context, _ string, _ bool) (bool, error) {
	return false, nil
}

// recordingPrompt confirms every prompt and captures the messages shown.
type recordingPrompt struct {
	messages []string
}

func (p *recordingPrompt) confirm(_ context.Context, msg string, _ bool) (bool, error) {
	p.messages = append(p.messages, msg)
	return true, nil
}

func defaultReconcileOptions() ReconcileOptions {
	return ReconcileOptions{
		Recreate:             api.RecreateDiverged,
		RecreateDependencies: api.RecreateDiverged,
		Inherit:              true,
	}
}

// --- Network tests ---

func TestReconcileNetworks_CreateMissing(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Networks: types.Networks{
			"frontend": {Name: "myproject_frontend"},
			"backend":  {Name: "myproject_backend"},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// Sorted alphabetically: backend before frontend
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 network:backend, CreateNetwork, not found
[] -> #2 network:frontend, CreateNetwork, not found
`)+"\n")
}

func TestReconcileNetworks_ExistingMatch(t *testing.T) {
	nw := types.NetworkConfig{Name: "myproject_frontend"}
	hash, err := confighash.NetworkHash(&nw)
	assert.NilError(t, err)

	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"frontend": nw},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: hash}},
		},
		Volumes: map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty())
}

func TestReconcileNetworks_ExternalSkipped(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Networks: types.Networks{
			"ext": {Name: "external_net", External: true},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty())
}

// networkAttachedContainer builds an observed container of `service` connected
// to the "myproject_frontend" network (keyed by network name, as Docker reports
// it) and up to date (its config-hash matches), so a network divergence
// reconnects it rather than recreating it.
func networkAttachedContainer(t *testing.T, svc types.ServiceConfig, id string) observedContainer {
	t.Helper()
	hash := mustServiceHash(t, svc)
	return observedContainer{
		ID: id, Number: 1, State: container.StateRunning, ConfigHash: hash,
		ConnectedNetworks: map[string]string{"myproject_frontend": "net1"},
		Summary: container.Summary{
			ID: id, State: container.StateRunning,
			Labels: map[string]string{api.ServiceLabel: svc.Name, api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
		},
	}
}

// TestReconcileNetworks_Diverged asserts the Option-A recreation sequence for a
// diverged network: attached containers are stopped and disconnected, the
// network is removed then recreated, and the same containers are reconnected —
// not recreated.
func TestReconcileNetworks_Diverged(t *testing.T) {
	web := types.ServiceConfig{Name: "web", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"frontend": {}}}}
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"frontend": {Name: "myproject_frontend", Driver: "overlay"}},
		Services: types.Services{"web": web},
	}
	// Replica 2, so a reconnect that hard-codes the replica number is caught.
	oc := networkAttachedContainer(t, web, "c1aabbccddee")
	oc.Number = 2
	oc.Summary.Labels[api.ContainerNumberLabel] = "2"
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"web": {oc}},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: "oldhash"}},
		},
		Volumes: map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:2, StopContainer, network frontend config changed
[1] -> #2 service:web:2, DisconnectNetwork, network frontend recreate
[2] -> #3 network:frontend, RemoveNetwork, config hash diverged
[3] -> #4 network:frontend, CreateNetwork, recreate after config change
[4] -> #5 service:web:2, ConnectNetwork, network frontend recreate
`)+"\n")

	// The reconnect carries what the executor needs to rebuild the endpoint
	// settings the container got at creation.
	connect := plan.Nodes[4].Operation
	assert.Equal(t, connect.Service.Name, "web")
	assert.DeepEqual(t, connect.Service.Networks, web.Networks)
	assert.Equal(t, connect.Number, 2)
	assert.Equal(t, connect.NetworkKey, "frontend")
}

// A service migrated from regular replicas to a provider must have its old
// containers condemned by the plan: they are neither converged (a provider
// service has no replicas) nor orphaned (the service is still in the model),
// yet they hold the canonical container name the relay takes over and the
// service's network alias. The relay itself is the provider service's
// legitimate container and must be left alone.
func TestReconcileService_ProviderMigrationRemovesStaleReplicas(t *testing.T) {
	db := types.ServiceConfig{Name: "db", Provider: &types.ServiceProviderConfig{Type: "test"}}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"db": db},
	}
	stale := observedContainer{
		ID: "old-db", Number: 1, State: container.StateRunning, ConfigHash: "prehash",
		Summary: container.Summary{
			ID: "old-db", State: container.StateRunning,
			Labels: map[string]string{
				api.ServiceLabel:         "db",
				api.ContainerNumberLabel: "1",
				api.ConfigHashLabel:      "prehash",
			},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"db": {stale}},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// the provider run deploys the relay under the canonical name: it must
	// depend on the removal that frees it
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, service is now provider-backed
[1] -> #2 service:db:1, RemoveContainer, service is now provider-backed
[2] -> #3 provider:db, RunProvider, provider service
`)+"\n")
}

// An up-to-date relay container observed for a provider service is NOT the
// plan's to touch: ensureServiceRelay converges it during the provider run.
func TestReconcileService_ProviderRelayLeftAlone(t *testing.T) {
	db := types.ServiceConfig{Name: "db", Provider: &types.ServiceProviderConfig{Type: "test"}}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"db": db},
	}
	relay := observedContainer{
		ID: "relay-db", Number: 1, State: container.StateRunning, ConfigHash: "relay-identity",
		Summary: container.Summary{
			ID: "relay-db", State: container.StateRunning,
			Labels: map[string]string{
				api.ServiceLabel:         "db",
				api.ContainerNumberLabel: "1",
				api.ConfigHashLabel:      "relay-identity",
				api.RelayLabel:           "relay-identity",
			},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"db": {relay}},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 provider:db, RunProvider, provider service
`)+"\n")
}

// A provider's relay is a singleton network stand-in, never itself a
// replica: `compose scale`/`deploy.replicas` on a provider-backed service
// must still plan exactly one OpRunProvider node, whatever count was
// requested -- the value is neither rejected nor acted on by Compose, it is
// passed through unmodified to the provider over its control channel
// (GetServiceConfigType marshals the whole resolved ServiceConfig), which
// decides what to do with it for the resource it actually manages.
func TestReconcileService_ProviderScaleNeverMultipliesTheRelay(t *testing.T) {
	scale := 3
	db := types.ServiceConfig{
		Name:     "db",
		Provider: &types.ServiceProviderConfig{Type: "test"},
		Scale:    &scale,
	}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"db": db},
	}
	observed := emptyObserved()

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 provider:db, RunProvider, provider service
`)+"\n")
}

// A container that is no longer attached to the diverged network (a previous
// run stopped and disconnected it, then failed before reconnecting it) must not
// be disconnected again: Docker rejects it with "not connected to the network"
// and the plan would fail forever. It is still reconnected to the fresh network,
// which is what repairs it.
func TestReconcileNetworks_DivergedSkipsDisconnectOfDetachedContainer(t *testing.T) {
	project, observed := restrictedNetworkProject(t, false)
	detached := &observed.Containers["web"][0]
	detached.State = container.StateExited
	detached.ConnectedNetworks = map[string]string{}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// RemoveNetwork still waits for the stop, which stands in for the missing
	// disconnect. The detached container also counts as a network mismatch, so
	// it is recreated on top of being reconnected.
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, network frontend config changed
[1] -> #2 network:frontend, RemoveNetwork, config hash diverged
[2] -> #3 network:frontend, CreateNetwork, recreate after config change
[3] -> #4 service:web:1, ConnectNetwork, network frontend recreate
[3] -> #5 service:web:1, CreateContainer, config changed (tmpName) [recreate:web:1]
[1,4,5] -> #6 service:web:1, RemoveContainer, replaced by #5 [recreate:web:1]
[6] -> #7 service:web:1, RenameContainer, finalize recreate [recreate:web:1]
`)+"\n")
}

// Only the replica that lost its attachment skips the disconnect: the one still
// attached keeps its stop → disconnect chain, and the removal waits for both.
func TestReconcileNetworks_DivergedDisconnectsOnlyAttachedReplicas(t *testing.T) {
	web := types.ServiceConfig{Name: "web", Scale: intPtr(2), ContainerSpec: types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"frontend": {}}}}
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"frontend": {Name: "myproject_frontend", Driver: "overlay"}},
		Services: types.Services{"web": web},
	}
	detached := networkAttachedContainer(t, web, "c1aabbccddee")
	detached.ConnectedNetworks = map[string]string{}
	attached := networkAttachedContainer(t, web, "c2aabbccddee")
	attached.Number = 2
	attached.Summary.Labels[api.ContainerNumberLabel] = "2"
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"web": {detached, attached}},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: "oldhash"}},
		},
		Volumes: map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, network frontend config changed
[] -> #2 service:web:2, StopContainer, network frontend config changed
[2] -> #3 service:web:2, DisconnectNetwork, network frontend recreate
[1,3] -> #4 network:frontend, RemoveNetwork, config hash diverged
[4] -> #5 network:frontend, CreateNetwork, recreate after config change
[5] -> #6 service:web:1, ConnectNetwork, network frontend recreate
[5] -> #7 service:web:2, ConnectNetwork, network frontend recreate
[5] -> #8 service:web:1, CreateContainer, config changed (tmpName) [recreate:web:1]
[1,6,8] -> #9 service:web:1, RemoveContainer, replaced by #8 [recreate:web:1]
[9] -> #10 service:web:1, RenameContainer, finalize recreate [recreate:web:1]
`)+"\n")
}

// TestReconcileNetworks_DivergedAlsoRecreatesChangedContainer verifies the
// entangled case: when a container attached to a diverged network also has its
// own config changed, it is both reconnected (by the network recreate) and
// recreated (by reconcileContainers), with the reconnect ordered before the old
// container's removal so they don't race.
func TestReconcileNetworks_DivergedAlsoRecreatesChangedContainer(t *testing.T) {
	web := types.ServiceConfig{Name: "web", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"frontend": {}}}}
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"frontend": {Name: "myproject_frontend", Driver: "overlay"}},
		Services: types.Services{"web": web},
	}
	oc := networkAttachedContainer(t, web, "c1aabbccddee")
	oc.ConfigHash = "stale" // service config changed too -> reconcileContainers recreates
	oc.Summary.Labels[api.ConfigHashLabel] = "stale"
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"web": {oc}},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: "oldhash"}},
		},
		Volumes: map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// #5 is the reconnect of the old container; the recreate's RemoveContainer
	// (#7) depends on it (in addition to Stop #1 and Create #6).
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, network frontend config changed
[1] -> #2 service:web:1, DisconnectNetwork, network frontend recreate
[2] -> #3 network:frontend, RemoveNetwork, config hash diverged
[3] -> #4 network:frontend, CreateNetwork, recreate after config change
[4] -> #5 service:web:1, ConnectNetwork, network frontend recreate
[4] -> #6 service:web:1, CreateContainer, config changed (tmpName) [recreate:web:1]
[1,5,6] -> #7 service:web:1, RemoveContainer, replaced by #6 [recreate:web:1]
[7] -> #8 service:web:1, RenameContainer, finalize recreate [recreate:web:1]
`)+"\n")
}

func TestReconcileNetworks_DivergedMultipleServices(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Networks: types.Networks{
			"frontend": {Name: "myproject_frontend", Driver: "overlay"},
		},
		Services: types.Services{
			"web": {
				Name:  "web",
				Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"frontend": {}}},
			},
			"api": {
				Name:  "api",
				Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"frontend": {}}},
			},
		},
	}
	apiSvc := project.Services["api"]
	web := project.Services["web"]
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {networkAttachedContainer(t, web, "c1aabbccddee")},
			"api": {networkAttachedContainer(t, apiSvc, "c2aabbccddee")},
		},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: "oldhash"}},
		},
		Volumes: map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// Services sorted alphabetically: api before web. Each attached container is
	// stopped, disconnected and reconnected — not recreated (config unchanged).
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:api:1, StopContainer, network frontend config changed
[1] -> #2 service:api:1, DisconnectNetwork, network frontend recreate
[] -> #3 service:web:1, StopContainer, network frontend config changed
[3] -> #4 service:web:1, DisconnectNetwork, network frontend recreate
[2,4] -> #5 network:frontend, RemoveNetwork, config hash diverged
[5] -> #6 network:frontend, CreateNetwork, recreate after config change
[6] -> #7 service:api:1, ConnectNetwork, network frontend recreate
[6] -> #8 service:web:1, ConnectNetwork, network frontend recreate
`)+"\n")
}

// TestReconcileNetworks_Renamed verifies that renaming a network (the label
// matched live network carries a different name) migrates the attached container
// onto the new network. The new network is created independently of the old one,
// and the old network's removal is best-effort cleanup (it does not gate the
// migration), so a network still in use by non-Compose containers cannot block a
// rename.
func TestReconcileNetworks_Renamed(t *testing.T) {
	web := types.ServiceConfig{Name: "web", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"frontend": {}}}}
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"frontend": {Name: "myproject_frontend_v2", Driver: "overlay"}},
		Services: types.Services{"web": web},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"web": {networkAttachedContainer(t, web, "c1aabbccddee")}},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: mustNetworkHash(t, types.NetworkConfig{Name: "myproject_frontend", Driver: "overlay"})}},
		},
		Volumes: map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// CreateNetwork (#4) does not depend on RemoveNetwork (#3): the new network
	// has a different name, so it is created independently and the old removal is
	// best-effort. The reconnect (#5) waits for the new network and for the
	// container to leave the old one.
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, network frontend config changed
[1] -> #2 service:web:1, DisconnectNetwork, network frontend recreate
[2] -> #3 network:frontend, RemoveNetwork, renamed (best-effort cleanup)
[] -> #4 network:frontend, CreateNetwork, renamed
[2,4] -> #5 service:web:1, ConnectNetwork, network frontend recreate
`)+"\n")

	// The old-network removal is best-effort; the new name is created.
	var removed, created string
	for _, n := range plan.Nodes {
		switch n.Operation.Type {
		case planning.OpRemoveNetwork:
			removed = n.Operation.Name
			assert.Assert(t, n.Operation.BestEffort, "rename removal must be best-effort")
		case planning.OpCreateNetwork:
			created = n.Operation.Name
		}
	}
	assert.Equal(t, removed, "myproject_frontend")
	assert.Equal(t, created, "myproject_frontend_v2")
}

// TestReconcileNetworks_UnmanagedMatchReused verifies that a network discovered
// by name but not owned by the project (empty ConfigHash — see
// collectObservedState) is reused untouched: no create, no recreation.
func TestReconcileNetworks_UnmanagedMatchReused(t *testing.T) {
	project := &types.Project{
		Name:     "myproject",
		Networks: types.Networks{"frontend": {Name: "myproject_frontend", Driver: "overlay"}},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: ""}},
		},
		Volumes: map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), "unmanaged network must be reused untouched:\n%s", plan.String())
}

// --- Volume tests ---

func TestReconcileVolumes_CreateMissing(t *testing.T) {
	project := &types.Project{
		Name:    "myproject",
		Volumes: types.Volumes{"data": {Name: "myproject_data"}},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 volume:data, CreateVolume, not found
`)+"\n")
}

func TestReconcileVolumes_ExistingMatch(t *testing.T) {
	vol := types.VolumeConfig{Name: "myproject_data", Driver: "local"}
	hash, err := confighash.VolumeHash(vol)
	assert.NilError(t, err)

	project := &types.Project{
		Name:    "myproject",
		Volumes: types.Volumes{"data": vol},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes: map[string][]observedVolume{
			"data": {{Name: "myproject_data", ConfigHash: hash}},
		},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty())
}

func TestReconcileVolumes_ExternalSkipped(t *testing.T) {
	project := &types.Project{
		Name:    "myproject",
		Volumes: types.Volumes{"ext": {Name: "external_vol", External: true}},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty())
}

// divergedVolumeProject builds a project with `count` services (db0, db1, ...),
// each scaled to `scale` and mounting the shared "data" volume, plus a matching
// observed state whose volume config-hash is stale ("oldhash"). Service and
// container config-hashes match, so the only divergence is the volume.
func divergedVolumeProject(t *testing.T, count, scale int) (*types.Project, *observedState) {
	t.Helper()
	vol := types.VolumeConfig{Name: "myproject_data", Driver: "local"}
	project := &types.Project{
		Name:     "myproject",
		Volumes:  types.Volumes{"data": vol},
		Services: types.Services{},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{"data": {{Name: vol.Name, ConfigHash: "oldhash"}}},
	}
	for s := 0; s < count; s++ {
		name := fmt.Sprintf("db%d", s)
		svc := types.ServiceConfig{
			Name:  name,
			Scale: intPtr(scale), ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{{Source: "data", Type: "volume"}}},
		}
		project.Services[name] = svc
		hash := mustServiceHash(t, svc)
		for n := 1; n <= scale; n++ {
			id := fmt.Sprintf("%s-%d", name, n)
			observed.Containers[name] = append(observed.Containers[name], observedContainer{
				ID: id, Number: n, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: id, State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: name, api.ContainerNumberLabel: strconv.Itoa(n), api.ConfigHashLabel: hash},
					Mounts: []container.MountPoint{{Type: "volume", Name: vol.Name}},
				},
			})
		}
	}
	return project, observed
}

// TestReconcileVolumes_DivergedConfirmed asserts the full recreation sequence for
// a diverged volume mounted by a single service: the container is stopped and
// removed, the volume is removed then recreated, and finally a fresh container is
// scheduled that depends on the new volume.
func TestReconcileVolumes_DivergedConfirmed(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db0:1, StopContainer, mounted volume config changed
[1] -> #2 service:db0:1, RemoveContainer, mounted volume config changed
[2] -> #3 volume:data, RemoveVolume, config hash diverged
[3] -> #4 volume:data, CreateVolume, recreate after config change
[4] -> #5 service:db0:1, CreateContainer, no existing container
`)+"\n")
}

// TestReconcileVolumes_DivergedDeclined verifies that declining the prompt leaves
// the volume (and the service that mounts it) untouched.
func TestReconcileVolumes_DivergedDeclined(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), declinePrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
}

// TestReconcileVolumes_DivergedNoRecordedHash verifies that a volume with no
// persisted config-hash (e.g. created by an older Compose) is left untouched and
// never prompts — matching the previous ensureVolume behavior.
func TestReconcileVolumes_DivergedNoRecordedHash(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)
	obs := observed.Volumes["data"][0]
	obs.ConfigHash = ""
	observed.Volumes["data"] = []observedVolume{obs}

	// noPrompt panics if consulted, proving the empty-hash guard short-circuits.
	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
}

// TestReconcileVolumes_DivergedPromptMessage asserts the confirmation message
// names the volume and warns about data loss.
func TestReconcileVolumes_DivergedPromptMessage(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)

	rec := &recordingPrompt{}
	_, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), rec.confirm)
	assert.NilError(t, err)
	assert.Equal(t, len(rec.messages), 1)
	assert.Equal(t, rec.messages[0], `Volume "myproject_data" exists but doesn't match configuration in compose file. Recreate (data will be lost)?`)
}

// TestReconcileVolumes_DivergedDisposable verifies that a volume tagged with
// the experimental x-disposable extension is recreated without ever
// consulting the prompt.
func TestReconcileVolumes_DivergedDisposable(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)
	vol := project.Volumes["data"]
	vol.Extensions = types.Extensions{"x-disposable": true}
	project.Volumes["data"] = vol

	// noPrompt panics if consulted, proving x-disposable short-circuits it.
	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, !plan.IsEmpty(), "expected the disposable volume to be recreated")
}

// TestReconcileVolumes_DivergedDisposableFalse verifies that an explicit
// x-disposable: false still goes through the confirmation prompt.
func TestReconcileVolumes_DivergedDisposableFalse(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)
	vol := project.Volumes["data"]
	vol.Extensions = types.Extensions{"x-disposable": false}
	project.Volumes["data"] = vol

	// Prove the prompt was consulted (and declined), not silently skipped.
	var called int
	recordDecline := func(_ context.Context, _ string, _ bool) (bool, error) {
		called++
		return false, nil
	}
	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), recordDecline)
	assert.NilError(t, err)
	assert.Equal(t, called, 1, "expected the prompt to be consulted exactly once for x-disposable: false")
	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
}

// TestReconcileVolumes_DivergedDisposableMalformed verifies that a malformed
// x-disposable value (wrong type) is not fatal: it falls back to the safe,
// prompt-gated path instead of aborting the whole reconcile.
func TestReconcileVolumes_DivergedDisposableMalformed(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)
	vol := project.Volumes["data"]
	vol.Extensions = types.Extensions{"x-disposable": []string{"not-a-bool"}}
	project.Volumes["data"] = vol

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), declinePrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
}

// x-disposable only replaces the prompt: the guards that run before it still
// decide whether the volume is recreated at all.
func TestReconcileVolumes_DisposableKeepsTheGuardsBeforeThePrompt(t *testing.T) {
	disposable := func(project *types.Project) {
		vol := project.Volumes["data"]
		vol.Extensions = types.Extensions{"x-disposable": true}
		project.Volumes["data"] = vol
	}

	t.Run("no recorded hash", func(t *testing.T) {
		project, observed := divergedVolumeProject(t, 1, 1)
		disposable(project)
		obs := observed.Volumes["data"][0]
		obs.ConfigHash = ""
		observed.Volumes["data"] = []observedVolume{obs}

		plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
		assert.NilError(t, err)
		assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
	})

	t.Run("renamed volume is created, the old one is kept", func(t *testing.T) {
		project, observed := divergedVolumeProject(t, 1, 1)
		disposable(project)
		obs := observed.Volumes["data"][0]
		obs.Name = "myproject_old"
		observed.Volumes["data"] = []observedVolume{obs}

		plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
		assert.NilError(t, err)
		for _, node := range plan.Nodes {
			assert.Assert(t, node.Operation.Type != planning.OpRemoveVolume, "a rename never removes the old volume:\n%s", plan.String())
		}
		assert.Assert(t, strings.Contains(plan.String(), "CreateVolume"), "expected the renamed volume to be created:\n%s", plan.String())
	})

	t.Run("used outside the selection", func(t *testing.T) {
		project, observed := restrictedVolumeProject(t, true, false)
		disposable(project)

		plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
		assert.NilError(t, err)
		assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
	})
}

// --no-recreate keeps what exists as-is even when its configuration diverged:
// x-disposable does not recreate the volume behind that flag's back, the prompt
// is still the way to get there.
func TestReconcileVolumes_DivergedDisposableNoRecreate(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)
	vol := project.Volumes["data"]
	vol.Extensions = types.Extensions{"x-disposable": true}
	project.Volumes["data"] = vol

	var called int
	recordDecline := func(_ context.Context, _ string, _ bool) (bool, error) {
		called++
		return false, nil
	}
	options := defaultReconcileOptions()
	options.Recreate = api.RecreateNever
	options.RecreateDependencies = api.RecreateNever
	plan, err := reconcile(t.Context(), project, observed, options, recordDecline)
	assert.NilError(t, err)
	assert.Equal(t, called, 1, "expected the prompt to be consulted once under --no-recreate")
	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
}

// compose watch's initial up passes RecreateDependencies=never but still
// recreates a diverged volume: x-disposable applies there too.
func TestReconcileVolumes_DivergedDisposableWatchUp(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)
	vol := project.Volumes["data"]
	vol.Extensions = types.Extensions{"x-disposable": true}
	project.Volumes["data"] = vol

	options := defaultReconcileOptions()
	options.Recreate = api.RecreateDiverged
	options.RecreateDependencies = api.RecreateNever
	plan, err := reconcile(t.Context(), project, observed, options, noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, !plan.IsEmpty(), "expected the disposable volume to be recreated without prompt")
}

// TestReconcileVolumes_DivergedPromptError propagates a prompt failure.
func TestReconcileVolumes_DivergedPromptError(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 1)

	boom := func(_ context.Context, _ string, _ bool) (bool, error) { return false, errors.New("boom") }
	_, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), boom)
	assert.ErrorContains(t, err, "boom")
}

// TestReconcileVolumes_DivergedConfirmedScaleN verifies every replica of a
// service mounting the diverged volume is removed, and the same number of fresh
// replicas is recreated after the volume.
func TestReconcileVolumes_DivergedConfirmedScaleN(t *testing.T) {
	project, observed := divergedVolumeProject(t, 1, 2)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db0:1, StopContainer, mounted volume config changed
[1] -> #2 service:db0:1, RemoveContainer, mounted volume config changed
[] -> #3 service:db0:2, StopContainer, mounted volume config changed
[3] -> #4 service:db0:2, RemoveContainer, mounted volume config changed
[2,4] -> #5 volume:data, RemoveVolume, config hash diverged
[5] -> #6 volume:data, CreateVolume, recreate after config change
[6] -> #7 service:db0:1, CreateContainer, no existing container
[6] -> #8 service:db0:2, CreateContainer, no existing container
`)+"\n")
}

// TestReconcileVolumes_DivergedConfirmedMultipleServices verifies that two
// services mounting the same diverged volume are both recreated, the volume is
// removed only after both services' containers are gone, and both fresh
// containers depend on the single CreateVolume node.
func TestReconcileVolumes_DivergedConfirmedMultipleServices(t *testing.T) {
	project, observed := divergedVolumeProject(t, 2, 1)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db0:1, StopContainer, mounted volume config changed
[1] -> #2 service:db0:1, RemoveContainer, mounted volume config changed
[] -> #3 service:db1:1, StopContainer, mounted volume config changed
[3] -> #4 service:db1:1, RemoveContainer, mounted volume config changed
[2,4] -> #5 volume:data, RemoveVolume, config hash diverged
[5] -> #6 volume:data, CreateVolume, recreate after config change
[6] -> #7 service:db0:1, CreateContainer, no existing container
[6] -> #8 service:db1:1, CreateContainer, no existing container
`)+"\n")
}

// TestReconcileVolumes_DivergedConfirmedSharedContainer verifies that a service
// mounting two diverged volumes has its container stopped/removed only once, both
// volumes are recreated, and the fresh container depends on both CreateVolume
// nodes.
func TestReconcileVolumes_DivergedConfirmedSharedContainer(t *testing.T) {
	vol1 := types.VolumeConfig{Name: "myproject_data1", Driver: "local"}
	vol2 := types.VolumeConfig{Name: "myproject_data2", Driver: "local"}
	svc := types.ServiceConfig{
		Name:  "db",
		Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{
			{Source: "data1", Type: "volume"},
			{Source: "data2", Type: "volume"},
		}},
	}
	project := &types.Project{
		Name:     "myproject",
		Volumes:  types.Volumes{"data1": vol1, "data2": vol2},
		Services: types.Services{"db": svc},
	}
	hash := mustServiceHash(t, svc)
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"db": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "db", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
					Mounts: []container.MountPoint{{Type: "volume", Name: vol1.Name}, {Type: "volume", Name: vol2.Name}},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes: map[string][]observedVolume{
			"data1": {{Name: vol1.Name, ConfigHash: "oldhash"}},
			"data2": {{Name: vol2.Name, ConfigHash: "oldhash"}},
		},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, mounted volume config changed
[1] -> #2 service:db:1, RemoveContainer, mounted volume config changed
[2] -> #3 volume:data1, RemoveVolume, config hash diverged
[3] -> #4 volume:data1, CreateVolume, recreate after config change
[2] -> #5 volume:data2, RemoveVolume, config hash diverged
[5] -> #6 volume:data2, CreateVolume, recreate after config change
[4,6] -> #7 service:db:1, CreateContainer, no existing container
`)+"\n")
}

// TestReconcileVolumes_DivergedPartialConfirm verifies that when several volumes
// diverge but the user confirms only one, only the confirmed volume (and the
// services mounting it) is recreated.
func TestReconcileVolumes_DivergedPartialConfirm(t *testing.T) {
	vol1 := types.VolumeConfig{Name: "myproject_data1", Driver: "local"}
	vol2 := types.VolumeConfig{Name: "myproject_data2", Driver: "local"}
	svc1 := types.ServiceConfig{Name: "db1", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{{Source: "data1", Type: "volume"}}}}
	svc2 := types.ServiceConfig{Name: "db2", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{{Source: "data2", Type: "volume"}}}}
	project := &types.Project{
		Name:     "myproject",
		Volumes:  types.Volumes{"data1": vol1, "data2": vol2},
		Services: types.Services{"db1": svc1, "db2": svc2},
	}
	h1, h2 := mustServiceHash(t, svc1), mustServiceHash(t, svc2)
	mountedContainer := func(id, service, hash, volName string) observedContainer {
		return observedContainer{
			ID: id, Number: 1, State: container.StateRunning, ConfigHash: hash,
			Summary: container.Summary{
				ID: id, State: container.StateRunning,
				Labels: map[string]string{api.ServiceLabel: service, api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				Mounts: []container.MountPoint{{Type: "volume", Name: volName}},
			},
		}
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"db1": {mountedContainer("c1", "db1", h1, vol1.Name)},
			"db2": {mountedContainer("c2", "db2", h2, vol2.Name)},
		},
		Networks: map[string][]observedNetwork{},
		Volumes: map[string][]observedVolume{
			"data1": {{Name: vol1.Name, ConfigHash: "oldhash"}},
			"data2": {{Name: vol2.Name, ConfigHash: "oldhash"}},
		},
	}

	// Confirm data1 only (sorted order: data1 prompted first).
	first := true
	prompt := func(_ context.Context, _ string, _ bool) (bool, error) {
		if first {
			first = false
			return true, nil
		}
		return false, nil
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), prompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db1:1, StopContainer, mounted volume config changed
[1] -> #2 service:db1:1, RemoveContainer, mounted volume config changed
[2] -> #3 volume:data1, RemoveVolume, config hash diverged
[3] -> #4 volume:data1, CreateVolume, recreate after config change
[4] -> #5 service:db1:1, CreateContainer, no existing container
`)+"\n")
}

// TestReconcileVolumes_DivergedCascadesToDependent verifies that recreating a
// volume cascades to a dependent that shares the mounting service's mounts via
// volumes_from: the dependent keeps a "container:<id>" reference at runtime, so
// it must be recreated even though its own config is unchanged.
func TestReconcileVolumes_DivergedCascadesToDependent(t *testing.T) {
	vol := types.VolumeConfig{Name: "myproject_data", Driver: "local"}
	owner := types.ServiceConfig{
		Name: "owner",

		Scale: intPtr(1), ContainerSpec: types.ContainerSpec{
			Image: "alpine",

			Volumes: []types.ServiceVolumeConfig{{Source: "data", Type: "volume"}},
		},
	}
	dependent := types.ServiceConfig{
		Name: "dependent",

		Scale: intPtr(1), ContainerSpec: types.ContainerSpec{
			Image: "alpine",

			VolumesFrom: []string{"owner"},
		}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"owner": {Condition: types.ServiceConditionStarted, Restart: true, Required: true}}},
	}
	project := &types.Project{
		Name:     "myproject",
		Volumes:  types.Volumes{"data": vol},
		Services: types.Services{"owner": owner, "dependent": dependent},
	}

	ownerHash := mustServiceHash(t, owner)
	ownerSummary := container.Summary{
		ID: "owner-1", State: container.StateRunning,
		Labels: map[string]string{api.ServiceLabel: "owner", api.ContainerNumberLabel: "1", api.ConfigHashLabel: ownerHash},
		Mounts: []container.MountPoint{{Type: "volume", Name: vol.Name}},
	}
	dependentHash := mustResolvedServiceHash(t, dependent, map[string]Containers{"owner": {ownerSummary}})
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"owner": {{ID: "owner-1", Number: 1, State: container.StateRunning, ConfigHash: ownerHash, Summary: ownerSummary}},
			"dependent": {{
				ID: "dependent-1", Number: 1, State: container.StateRunning, ConfigHash: dependentHash,
				Summary: container.Summary{
					ID: "dependent-1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "dependent", api.ContainerNumberLabel: "1", api.ConfigHashLabel: dependentHash},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{"data": {{Name: vol.Name, ConfigHash: "oldhash"}}},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)

	// The dependent inherits the volume mount via volumes_from, so its container
	// must be stopped and removed before RemoveVolume (#5 depends on both #2 and
	// #4) — otherwise the removal would fail with "volume in use". Both fresh
	// containers are then gated on the new volume: owner (#7) depends on
	// CreateVolume (#6), and the dependent (#8) depends on owner (#7).
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:dependent:1, StopContainer, mounted volume config changed
[1] -> #2 service:dependent:1, RemoveContainer, mounted volume config changed
[] -> #3 service:owner:1, StopContainer, mounted volume config changed
[3] -> #4 service:owner:1, RemoveContainer, mounted volume config changed
[2,4] -> #5 volume:data, RemoveVolume, config hash diverged
[5] -> #6 volume:data, CreateVolume, recreate after config change
[6] -> #7 service:owner:1, CreateContainer, no existing container
[7] -> #8 service:dependent:1, CreateContainer, no existing container
`)+"\n")
}

// TestReconcileVolumes_DivergedVolumesFromRemovedBeforeVolume specifically guards
// against a "volume in use" failure: a service reaching the diverged volume only
// through volumes_from (never mounting it directly) must still have its container
// removed before the volume is removed.
func TestReconcileVolumes_DivergedVolumesFromRemovedBeforeVolume(t *testing.T) {
	vol := types.VolumeConfig{Name: "myproject_data", Driver: "local"}
	owner := types.ServiceConfig{
		Name: "owner",

		Scale: intPtr(1), ContainerSpec: types.ContainerSpec{
			Image: "alpine",

			Volumes: []types.ServiceVolumeConfig{{Source: "data", Type: "volume"}},
		},
	}
	// consumer inherits owner's mounts (including data) but never declares the
	// volume itself.
	consumer := types.ServiceConfig{
		Name: "consumer",

		Scale: intPtr(1), ContainerSpec: types.ContainerSpec{
			Image: "alpine",

			VolumesFrom: []string{"owner"},
		}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"owner": {Condition: types.ServiceConditionStarted, Required: true}}},
	}
	project := &types.Project{
		Name:     "myproject",
		Volumes:  types.Volumes{"data": vol},
		Services: types.Services{"owner": owner, "consumer": consumer},
	}
	ownerHash := mustServiceHash(t, owner)
	ownerSummary := container.Summary{
		ID: "owner-1", State: container.StateRunning,
		Labels: map[string]string{api.ServiceLabel: "owner", api.ContainerNumberLabel: "1", api.ConfigHashLabel: ownerHash},
		Mounts: []container.MountPoint{{Type: "volume", Name: vol.Name}},
	}
	consumerHash := mustResolvedServiceHash(t, consumer, map[string]Containers{"owner": {ownerSummary}})
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"owner": {{ID: "owner-1", Number: 1, State: container.StateRunning, ConfigHash: ownerHash, Summary: ownerSummary}},
			"consumer": {{
				ID: "consumer-1", Number: 1, State: container.StateRunning, ConfigHash: consumerHash,
				Summary: container.Summary{
					ID: "consumer-1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "consumer", api.ContainerNumberLabel: "1", api.ConfigHashLabel: consumerHash},
					// Docker materializes the inherited mount on the consumer.
					Mounts: []container.MountPoint{{Type: "volume", Name: vol.Name}},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{"data": {{Name: vol.Name, ConfigHash: "oldhash"}}},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)

	planStr := plan.String()
	// The volumes_from consumer is stopped and removed as part of the volume
	// recreation batch, even though it never declares the volume.
	assert.Assert(t, strings.Contains(planStr, "service:consumer:1, RemoveContainer, mounted volume config changed"),
		"volumes_from consumer must be removed before RemoveVolume:\n%s", planStr)

	// RemoveVolume must depend on the consumer's RemoveContainer node.
	var removeConsumer, removeVolume *planning.PlanNode
	for _, n := range plan.Nodes {
		if n.Operation.Type == planning.OpRemoveContainer && n.Operation.ResourceID == "service:consumer:1" {
			removeConsumer = n
		}
		if n.Operation.Type == planning.OpRemoveVolume {
			removeVolume = n
		}
	}
	assert.Assert(t, removeConsumer != nil, "no RemoveContainer for consumer:\n%s", planStr)
	assert.Assert(t, removeVolume != nil, "no RemoveVolume:\n%s", planStr)
	found := false
	for _, dep := range removeVolume.DependsOn {
		if dep == removeConsumer {
			found = true
			break
		}
	}
	assert.Assert(t, found, "RemoveVolume must depend on the consumer's RemoveContainer:\n%s", planStr)
}

// TestReconcileVolumes_UnmanagedMatchReused verifies that a volume discovered by
// name but not owned by the project (empty ConfigHash — see collectObservedState)
// is reused untouched: no create, no recreation, and no prompt.
func TestReconcileVolumes_UnmanagedMatchReused(t *testing.T) {
	project := &types.Project{
		Name:    "myproject",
		Volumes: types.Volumes{"data": {Name: "myproject_data", Driver: "local"}},
		Services: types.Services{
			"db": {Name: "db", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{{Source: "data", Type: "volume"}}}},
		},
	}
	dbHash := mustServiceHash(t, project.Services["db"])
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"db": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: dbHash,
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "db", api.ContainerNumberLabel: "1", api.ConfigHashLabel: dbHash},
					Mounts: []container.MountPoint{{Type: "volume", Name: "myproject_data"}},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		// Unmanaged match: name resolved, but no config hash recorded.
		Volumes: map[string][]observedVolume{"data": {{Name: "myproject_data", ConfigHash: ""}}},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), "unmanaged volume must be reused untouched:\n%s", plan.String())
}

// TestReconcileVolumes_RenamedIsAdditive verifies that renaming a volume (the
// label-matched live volume carries a different name) creates the new volume and
// leaves the old one — and its data — untouched, without prompting.
func TestReconcileVolumes_RenamedIsAdditive(t *testing.T) {
	project := &types.Project{
		Name:    "myproject",
		Volumes: types.Volumes{"data": {Name: "myproject_data_v2", Driver: "local"}},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		// Same compose key "data", but the live volume still has the old name.
		Volumes: map[string][]observedVolume{
			"data": {{Name: "myproject_data", ConfigHash: mustVolumeHash(t, types.VolumeConfig{Name: "myproject_data", Driver: "local"})}},
		},
	}

	// noPrompt: a rename must not prompt for destructive recreation.
	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 volume:data, CreateVolume, renamed
`)+"\n")
}

// TestReconcileVolumes_RenamedMigratesContainers verifies that a rename migrates
// the containers mounting the volume onto the freshly created one within the same
// up (matching the pre-reconcile ensureVolume behavior): the new volume is
// created additively (no RemoveVolume), and the container is recreated because
// its mount no longer matches the desired volume name.
func TestReconcileVolumes_RenamedMigratesContainers(t *testing.T) {
	project := &types.Project{
		Name:    "myproject",
		Volumes: types.Volumes{"data": {Name: "myproject_data_v2", Driver: "local"}},
		Services: types.Services{
			"db": {Name: "db", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{{Source: "data", Type: "volume"}}}},
		},
	}
	dbHash := mustServiceHash(t, project.Services["db"])
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"db": {{
				ID: "c1aabbccddee", Number: 1, State: container.StateRunning, ConfigHash: dbHash,
				Summary: container.Summary{
					ID: "c1aabbccddee", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "db", api.ContainerNumberLabel: "1", api.ConfigHashLabel: dbHash},
					// The existing container is still mounted on the old volume.
					Mounts: []container.MountPoint{{Type: "volume", Name: "myproject_data"}},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes: map[string][]observedVolume{
			"data": {{Name: "myproject_data", ConfigHash: mustVolumeHash(t, types.VolumeConfig{Name: "myproject_data", Driver: "local"})}},
		},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// New volume created additively (no RemoveVolume), and the container is
	// recreated to migrate onto it.
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 volume:data, CreateVolume, renamed
[1] -> #2 service:db:1, CreateContainer, config changed (tmpName) [recreate:db:1]
[2] -> #3 service:db:1, StopContainer, replaced by #2 [recreate:db:1]
[3] -> #4 service:db:1, RemoveContainer, replaced by #2 [recreate:db:1]
[4] -> #5 service:db:1, RenameContainer, finalize recreate [recreate:db:1]
`)+"\n")
}

// TestReconcileVolumes_DivergedUnmountedVolume verifies that a diverged volume
// declared by the project but mounted by no running container is still recreated
// (no container operations, just remove + create).
func TestReconcileVolumes_DivergedUnmountedVolume(t *testing.T) {
	vol := types.VolumeConfig{Name: "myproject_data", Driver: "local"}
	project := &types.Project{
		Name:     "myproject",
		Volumes:  types.Volumes{"data": vol},
		Services: types.Services{},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{"data": {{Name: vol.Name, ConfigHash: "oldhash"}}},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 volume:data, RemoveVolume, config hash diverged
[1] -> #2 volume:data, CreateVolume, recreate after config change
`)+"\n")
}

// TestReconcileVolumes_DuplicateLabelSelectsDesired verifies that when two live
// volumes share the compose label (e.g. a leftover after a rename), the
// reconciler deterministically selects the one matching the desired name — so a
// no-op `up` stays a no-op regardless of the daemon's list order — and warns
// about the orphan rather than acting on it.
func TestReconcileVolumes_DuplicateLabelSelectsDesired(t *testing.T) {
	desired := types.VolumeConfig{Name: "pgdata_v2", Driver: "local"}
	project := &types.Project{Name: "myproject", Volumes: types.Volumes{"data": desired}}

	// Both orders must yield the same outcome (deterministic selection).
	current := observedVolume{Name: "pgdata_v2", ConfigHash: mustVolumeHash(t, desired)}
	orphan := observedVolume{Name: "pgdata_v1", ConfigHash: "old"}

	for _, order := range [][]observedVolume{{orphan, current}, {current, orphan}} {
		observed := &observedState{
			ProjectName: "myproject",
			Containers:  map[string][]observedContainer{},
			Networks:    map[string][]observedNetwork{},
			Volumes:     map[string][]observedVolume{"data": order},
		}

		hook := logrustest.NewGlobal()
		plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
		assert.NilError(t, err)
		assert.Assert(t, plan.IsEmpty(), "matching volume selected -> no-op, got:\n%s", plan.String())

		var warned bool
		for _, e := range hook.AllEntries() {
			if e.Level == logrus.WarnLevel && strings.Contains(e.Message, "pgdata_v1") {
				warned = true
			}
		}
		assert.Assert(t, warned, "orphan pgdata_v1 must be reported")
	}
}

// --- Container tests ---

func TestReconcileContainers_NewProject(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"web": {Name: "web", Scale: intPtr(1)},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"web": {}},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, CreateContainer, no existing container
`)+"\n")
}

func TestReconcileContainers_AlreadyRunning(t *testing.T) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(1)}
	hash := mustServiceHash(t, svc)

	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"web": svc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty())
}

func TestReconcileContainers_ConfigChanged(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"web": {Name: "web", Scale: intPtr(1)},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {{
				ID: "c1aabbccddee", Number: 1, State: container.StateRunning, ConfigHash: "oldhash",
				Summary: container.Summary{
					ID: "c1aabbccddee", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: "oldhash"},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, CreateContainer, config changed (tmpName) [recreate:web:1]
[1] -> #2 service:web:1, StopContainer, replaced by #1 [recreate:web:1]
[2] -> #3 service:web:1, RemoveContainer, replaced by #1 [recreate:web:1]
[3] -> #4 service:web:1, RenameContainer, finalize recreate [recreate:web:1]
`)+"\n")
}

func TestReconcileContainers_ScaleUp(t *testing.T) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(3)}
	hash := mustServiceHash(t, svc)

	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"web": svc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:2, CreateContainer, no existing container
[] -> #2 service:web:3, CreateContainer, no existing container
`)+"\n")
}

func TestReconcileContainers_ScaleDown(t *testing.T) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(1)}
	hash := mustServiceHash(t, svc)

	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"web": svc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {
				{
					ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: hash,
					Summary: container.Summary{
						ID: "c1", State: container.StateRunning,
						Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
					},
				},
				{
					ID: "c2", Number: 2, State: container.StateRunning, ConfigHash: hash,
					Summary: container.Summary{
						ID: "c2", State: container.StateRunning,
						Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "2", api.ConfigHashLabel: hash},
					},
				},
			},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:2, StopContainer, scale down
[1] -> #2 service:web:2, RemoveContainer, scale down
`)+"\n")
}

func TestReconcileContainers_ForceRecreate(t *testing.T) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(1)}
	hash := mustServiceHash(t, svc)

	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"web": svc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {{
				ID: "c1aabbccddee", Number: 1, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: "c1aabbccddee", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	opts := defaultReconcileOptions()
	opts.Recreate = api.RecreateForce

	plan, err := reconcile(t.Context(), project, observed, opts, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, CreateContainer, config changed (tmpName) [recreate:web:1]
[1] -> #2 service:web:1, StopContainer, replaced by #1 [recreate:web:1]
[2] -> #3 service:web:1, RemoveContainer, replaced by #1 [recreate:web:1]
[3] -> #4 service:web:1, RenameContainer, finalize recreate [recreate:web:1]
`)+"\n")
}

// A stopped container still refers to the networks it was attached to, and
// starting it after one was removed and created again fails (docker/compose#14516).
// Whatever its state, a container attached to another network than the one of the
// project, or to one that was removed, is recreated; one that was created and
// never started has no network ID yet, and is not.
func TestReconcileContainers_NetworkMismatchRecreates(t *testing.T) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"default": {}}}}
	hash := mustServiceHash(t, svc)

	for _, tc := range []struct {
		name      string
		state     container.ContainerState
		networkID string
		// removed is set when the network no longer exists, and is to be created again
		removed  bool
		recreate bool
	}{
		{"running on the current network", container.StateRunning, "net-new", false, false},
		{"running on another network", container.StateRunning, "net-old", false, true},
		{"exited on the current network", container.StateExited, "net-new", false, false},
		{"exited on another network", container.StateExited, "net-old", false, true},
		{"exited on a removed network", container.StateExited, "net-old", true, true},
		{"created and never started", container.StateCreated, "", false, false},
		{"created and never started, network removed", container.StateCreated, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := &types.Project{
				Name:     "myproject",
				Networks: types.Networks{"default": {Name: "myproject_default"}},
				Services: types.Services{"web": svc},
			}
			networks := map[string][]observedNetwork{"default": {{ID: "net-new", Name: "myproject_default"}}}
			if tc.removed {
				networks = map[string][]observedNetwork{}
			}
			observed := &observedState{
				ProjectName: "myproject",
				Containers: map[string][]observedContainer{
					"web": {{
						ID: "c1aabbccddee", Number: 1, State: tc.state, ConfigHash: hash,
						ConnectedNetworks: map[string]string{"myproject_default": tc.networkID},
						Summary: container.Summary{
							ID: "c1aabbccddee", State: tc.state,
							Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
						},
					}},
				},
				Networks: networks,
				Volumes:  map[string][]observedVolume{},
			}

			plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
			assert.NilError(t, err)
			assert.Equal(t, strings.Contains(plan.String(), "CreateContainer"), tc.recreate, plan.String())
		})
	}
}

func TestReconcileContainers_NeverRecreate(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"web": {Name: "web", Scale: intPtr(1)},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: "oldhash",
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: "oldhash"},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	opts := defaultReconcileOptions()
	opts.Recreate = api.RecreateNever

	plan, err := reconcile(t.Context(), project, observed, opts, noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty())
}

func TestReconcileContainers_ExitedIsNoop(t *testing.T) {
	svc := types.ServiceConfig{Name: "web", Scale: intPtr(1)}
	hash := mustServiceHash(t, svc)

	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"web": svc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web": {{
				ID: "c1", Number: 1, State: container.StateExited, ConfigHash: hash,
				Summary: container.Summary{
					ID: "c1", State: container.StateExited,
					Labels: map[string]string{api.ServiceLabel: "web", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	// Exited containers are left as-is: starting containers is not the plan engine's job
	assert.Assert(t, plan.IsEmpty())
}

// TestReconcileContainers_DependsOnChain verifies that a dependent service's
// container creation depends on the last plan node of the service it depends
// on (via reconciler.serviceNodes). Without this, services declared in
// depends_on could start before their dependencies' operations complete.
// Stale pre_start hook runners (left by a previous run that failed before
// removing them) are purged by the plan when pre_start is going to run again:
// hooks declared and no replica running at observation. Removals are
// best-effort (warn-only) and drop the runner's anonymous volumes.
func TestReconcileContainers_StaleHookRunnersPurged(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"app": {Name: "app", Scale: intPtr(1), PreStart: []types.PreStartHook{{}}},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		HookContainers: map[string][]observedContainer{
			"app": {
				// deliberately out of ID order: the plan sorts for determinism
				{ID: "stale-b-id", Summary: container.Summary{ID: "stale-b-id"}},
				{ID: "stale-a-id", Summary: container.Summary{ID: "stale-a-id"}},
			},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// The fresh runner (#4) waits for the replica create (live view final) and
	// for both purges (its deterministic name must be free).
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:app:1, CreateContainer, no existing container
[] -> #2 hook:app:stale:stale-a-id, RemoveContainer, stale pre_start hook container
[] -> #3 hook:app:stale:stale-b-id, RemoveContainer, stale pre_start hook container
[1,2,3] -> #4 hook:app:pre_start:0, CreateHookContainer, pre_start hook
`)+"\n")

	for _, n := range plan.Nodes {
		if n.Operation.Type != planning.OpRemoveContainer {
			continue
		}
		assert.Assert(t, n.Operation.BestEffort, "purge #%d must not abort the plan on failure", n.ID)
		assert.Assert(t, n.Operation.RemoveVolumes, "purge #%d must drop the runner's anonymous volumes", n.ID)
	}
}

// A service that dropped ALL its pre_start declarations still gets its stale
// runners purged (they are observed whenever any service in the model keeps
// hooks — see mergeHookContainers): without the purge they would accumulate
// until down, exactly what the per_replica path already guards against. No
// runner is created, of course.
func TestReconcileContainers_HooksRemovedStillPurgesStaleRunners(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			// app dropped its hooks; keeper still declares one, so the
			// observed state lists hook containers at all
			"app":    {Name: "app", Scale: intPtr(1)},
			"keeper": {Name: "keeper", Scale: intPtr(1), PreStart: []types.PreStartHook{{}}},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		HookContainers: map[string][]observedContainer{
			"app": {
				{ID: "stale-app-id", Summary: container.Summary{ID: "stale-app-id"}},
			},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	purged, created := false, 0
	for _, n := range plan.Nodes {
		if n.Operation.Type == planning.OpRemoveContainer && n.Operation.Container.ID == "stale-app-id" {
			purged = true
		}
		if n.Operation.Type == planning.OpCreateHookContainer && n.Operation.Service.Name == "app" {
			created++
		}
	}
	assert.Assert(t, purged, "app's stale runner must be purged despite app declaring no hook anymore:\n%s", plan)
	assert.Equal(t, created, 0, "no runner must be created for a hook-less service")
}

// A service scaled down to zero still gets its stale runners purged: hook
// containers live in HookContainers, not Containers, so the regular
// scale-down removal never touches them — without the purge they would
// accumulate until down. No runner is created, since no replica will start.
func TestReconcileContainers_ScaleZeroStillPurgesStaleRunners(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"app": {Name: "app", Scale: intPtr(0), PreStart: []types.PreStartHook{{}}},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		HookContainers: map[string][]observedContainer{
			"app": {
				{ID: "stale-app-id", Summary: container.Summary{ID: "stale-app-id"}},
			},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	purged, created := false, 0
	for _, n := range plan.Nodes {
		if n.Operation.Type == planning.OpRemoveContainer && n.Operation.Container.ID == "stale-app-id" {
			purged = true
		}
		if n.Operation.Type == planning.OpCreateHookContainer && n.Operation.Service.Name == "app" {
			created++
		}
	}
	assert.Assert(t, purged, "app's stale runner must be purged despite scale=0:\n%s", plan)
	assert.Equal(t, created, 0, "no runner must be created for a scale-0 service")
}

// A cold start of a hooked service plans one runner per declared hook,
// independently after the replica create — not chained to each other, since
// each targets the same already-live replica and has no reason to wait on a
// sibling hook's create.
func TestReconcileContainers_HookRunnersPlannedOnColdStart(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"app": {Name: "app", Scale: intPtr(1), PreStart: []types.PreStartHook{{}, {}}},
		},
	}
	observed := &observedState{
		ProjectName:    "myproject",
		Containers:     map[string][]observedContainer{},
		HookContainers: map[string][]observedContainer{},
		Networks:       map[string][]observedNetwork{},
		Volumes:        map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:app:1, CreateContainer, no existing container
[1] -> #2 hook:app:pre_start:0, CreateHookContainer, pre_start hook
[1] -> #3 hook:app:pre_start:1, CreateHookContainer, pre_start hook
`)+"\n")

	for _, n := range plan.Nodes {
		if n.Operation.Type != planning.OpCreateHookContainer {
			continue
		}
		assert.Equal(t, n.Operation.Name, getHookContainerName("myproject", "app", n.Operation.HookIndex))
	}
}

// per_replica is not yet supported (docker/compose#14259): runPreStart
// validates every declared hook up front and rejects the whole service
// before executing any of them, so planning creates for it here would only
// orphan runners that can never run. No hook runner is planned for such a
// service, even for its other, otherwise-valid hooks.
func TestReconcileContainers_HookRunnersNotPlannedWhenPerReplica(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"app": {
				Name:  "app",
				Scale: intPtr(1),
				PreStart: []types.PreStartHook{
					{},
					{PerReplica: true},
				},
			},
		},
	}
	observed := &observedState{
		ProjectName:    "myproject",
		Containers:     map[string][]observedContainer{},
		HookContainers: map[string][]observedContainer{},
		Networks:       map[string][]observedNetwork{},
		Volumes:        map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:app:1, CreateContainer, no existing container
`)+"\n")
}

// per_replica blocking the create loop (above) must not also block the
// stale-runner purge: a user switching a hook to per_replica: true must not
// be left with runners from a prior, non-per_replica generation
// accumulating forever (docker-agent review on #14221).
func TestReconcileContainers_StaleHookRunnersPurgedEvenWhenPerReplica(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"app": {
				Name:  "app",
				Scale: intPtr(1),
				PreStart: []types.PreStartHook{
					{PerReplica: true},
				},
			},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		HookContainers: map[string][]observedContainer{
			"app": {{ID: "stale-id", Summary: container.Summary{ID: "stale-id"}}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:app:1, CreateContainer, no existing container
[] -> #2 hook:app:stale:stale-id, RemoveContainer, stale pre_start hook container
`)+"\n")
}

// A running replica whose config diverged is recreated, so it will not be
// running when the start phase evaluates pre_start: the runner must be
// planned. The observed-running gate applies to replicas that SURVIVE the
// plan, not to the observation itself.
func TestReconcileContainers_HookRunnersPlannedOnRecreate(t *testing.T) {
	svc := types.ServiceConfig{Name: "app", Scale: intPtr(1), PreStart: []types.PreStartHook{{}}}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"app": svc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"app": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: "outdated",
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "app", api.ContainerNumberLabel: "1", api.ConfigHashLabel: "outdated"},
				},
			}},
		},
		HookContainers: map[string][]observedContainer{},
		Networks:       map[string][]observedNetwork{},
		Volumes:        map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	var hookCreates []*planning.PlanNode
	for _, n := range plan.Nodes {
		if n.Operation.Type == planning.OpCreateHookContainer {
			hookCreates = append(hookCreates, n)
		}
	}
	assert.Equal(t, len(hookCreates), 1, "recreated service must get its hook runner:\n%s", plan)
}

// A running replica surviving the plan gates pre_start off, so nothing is
// planned for the hooks: no fresh runner, and the stale runner stays — a
// genuinely failed hook container is retained for inspection as long as its
// service is otherwise up.
func TestReconcileContainers_StaleHookRunnersKeptWhenReplicaRunning(t *testing.T) {
	svc := types.ServiceConfig{Name: "app", Scale: intPtr(1), PreStart: []types.PreStartHook{{}}}
	hash := mustServiceHash(t, svc)
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"app": svc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"app": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "app", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				},
			}},
		},
		HookContainers: map[string][]observedContainer{
			"app": {{ID: "stale-a-id", Summary: container.Summary{ID: "stale-a-id"}}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty())
}

func TestReconcileContainers_DependsOnChain(t *testing.T) {
	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db": {Name: "db", Scale: intPtr(1)},
			"web": {
				Name:  "web",
				Scale: intPtr(1), WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{
					"db": {Condition: types.ServiceConditionStarted},
				}},
			},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// db has no dependencies, so its CreateContainer has no deps.
	// web depends on db, so its CreateContainer must depend on db's node #1.
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, CreateContainer, no existing container
[1] -> #2 service:web:1, CreateContainer, no existing container
`)+"\n")
}

// TestReconcileContainers_DependsOnScaleDown verifies that scale-down of a
// service still propagates through serviceNodes, so a dependent service waits
// for the scale-down's RemoveContainer to finish before starting its own ops.
func TestReconcileContainers_DependsOnScaleDown(t *testing.T) {
	svc := types.ServiceConfig{Name: "db", Scale: intPtr(0)}
	hash := mustServiceHash(t, svc)

	project := &types.Project{
		Name: "myproject",
		Services: types.Services{
			"db": svc,
			"web": {
				Name:  "web",
				Scale: intPtr(1), WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{
					"db": {Condition: types.ServiceConditionStarted},
				}},
			},
		},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"db": {{
				ID: "c1", Number: 1, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: "c1", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: "db", api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	// db scales 1→0: Stop+Remove. web's CreateContainer must depend on the
	// Remove (#2), proving serviceNodes is updated even when only scale-down
	// happens for the dependency.
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:db:1, StopContainer, scale down
[1] -> #2 service:db:1, RemoveContainer, scale down
[2] -> #3 service:web:1, CreateContainer, no existing container
`)+"\n")
}

func TestReconcileOrphans(t *testing.T) {
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{},
		Orphans: []observedContainer{{
			ID: "orphan1", Number: 1, Name: "myproject-old-1",
			Summary: container.Summary{ID: "orphan1"},
		}},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	opts := defaultReconcileOptions()
	opts.RemoveOrphans = true

	plan, err := reconcile(t.Context(), project, observed, opts, noPrompt)
	assert.NilError(t, err)

	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 orphan:myproject-old-1, StopContainer, orphaned container
[1] -> #2 orphan:myproject-old-1, RemoveContainer, orphaned container
`)+"\n")
}

// --- Service-reference resolution tests (issue #13878) ---
//
// When a service uses network_mode/ipc/pid: service:X or volumes_from: serviceName,
// the executor mutates the resolved field to "container:<id>" (or bare ID for
// volumes_from) before computing and persisting the config-hash. The reconciler
// must hash the same resolved form so that an unchanged config does not appear
// as a divergence on the next `up`.

// parentDependentObserved builds an observedState containing a "parent" container
// (running, with its own raw hash) and a "dependent" container whose hash was
// computed on the resolved form of its service.
func parentDependentObserved(t *testing.T, parent, dependent types.ServiceConfig) *observedState {
	t.Helper()
	const parentID = "parent_container_abc123"
	parentSummary := container.Summary{
		ID: parentID, State: container.StateRunning,
		Labels: map[string]string{
			api.ServiceLabel:         "parent",
			api.ContainerNumberLabel: "1",
			api.ConfigHashLabel:      mustServiceHash(t, parent),
		},
	}
	parentObserved := []observedContainer{{
		ID: parentID, Number: 1, State: container.StateRunning,
		ConfigHash: mustServiceHash(t, parent),
		Summary:    parentSummary,
	}}
	containersByService := map[string]Containers{"parent": {parentSummary}}
	dependentHash := mustResolvedServiceHash(t, dependent, containersByService)
	return &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"parent": parentObserved,
			"dependent": {{
				ID: "dependent_container_xyz", Number: 1, State: container.StateRunning,
				ConfigHash: dependentHash,
				Summary: container.Summary{
					ID: "dependent_container_xyz", State: container.StateRunning,
					Labels: map[string]string{
						api.ServiceLabel:         "dependent",
						api.ContainerNumberLabel: "1",
						api.ConfigHashLabel:      dependentHash,
					},
				},
			}},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}
}

// TestReconcileContainers_ServiceReference_NoRecreate covers every reference
// form mutated by resolveServiceReferences. The volumes_from "container:X"
// form is included because resolveVolumeFrom strips the prefix — the persisted
// hash differs from the raw user form even though no service reference is
// involved.
func TestReconcileContainers_ServiceReference_NoRecreate(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*types.ServiceConfig)
	}{
		{"network_mode_service", func(s *types.ServiceConfig) { s.NetworkMode = "service:parent" }},
		{"ipc_service", func(s *types.ServiceConfig) { s.Ipc = "service:parent" }},
		{"pid_service", func(s *types.ServiceConfig) { s.Pid = "service:parent" }},
		{"volumes_from_service", func(s *types.ServiceConfig) { s.VolumesFrom = []string{"parent"} }},
		{"volumes_from_container", func(s *types.ServiceConfig) { s.VolumesFrom = []string{"container:some_external"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := types.ServiceConfig{Name: "parent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Image: "alpine"}}
			dependent := types.ServiceConfig{Name: "dependent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Image: "alpine"}}
			tc.mutate(&dependent)
			project := &types.Project{
				Name:     "myproject",
				Services: types.Services{"parent": parent, "dependent": dependent},
			}
			plan, err := reconcile(t.Context(), project, parentDependentObserved(t, parent, dependent), defaultReconcileOptions(), noPrompt)
			assert.NilError(t, err)
			assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
		})
	}
}

// TestReconcileContainers_NamespaceParentRecreated_CascadesToDependent verifies
// that when a parent service is scheduled for recreation, dependents sharing
// its namespace (network_mode: service:X) are also recreated. Otherwise the
// dependent would keep a stale "container:<old_id>" reference at runtime.
// The implicit depends_on {restart: true} matches what compose-go's normalizer
// produces for namespace-sharing services, so planStopDependents fires too —
// the test also asserts the resulting Stop is not duplicated.
func TestReconcileContainers_NamespaceParentRecreated_CascadesToDependent(t *testing.T) {
	parent := types.ServiceConfig{Name: "parent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Image: "alpine"}}
	dependent := types.ServiceConfig{
		Name: "dependent", Scale: intPtr(1),
		ContainerSpec: types.ContainerSpec{Image: "alpine", NetworkMode: "service:parent"},
		WorkloadSpec:  types.WorkloadSpec{DependsOn: types.DependsOnConfig{"parent": {Condition: types.ServiceConditionStarted, Restart: true, Required: true}}},
	}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"parent": parent, "dependent": dependent},
	}
	observed := parentDependentObserved(t, parent, dependent)
	observed.Containers["parent"][0].ConfigHash = "stale_parent_hash"
	observed.Containers["parent"][0].Summary.Labels[api.ConfigHashLabel] = "stale_parent_hash"

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	planStr := plan.String()
	assert.Assert(t, strings.Contains(planStr, "service:parent:1, CreateContainer"), "parent must be recreated:\n%s", planStr)
	assert.Assert(t, strings.Contains(planStr, "service:dependent:1, CreateContainer"), "dependent must cascade-recreate:\n%s", planStr)
	// One Stop per container — planStopDependents must not duplicate the Stop
	// emitted by planRecreateContainer for the dependent.
	assert.Equal(t, strings.Count(planStr, "service:dependent:1, StopContainer"), 1, "duplicate Stop for dependent:\n%s", planStr)
}

// TestReconcileContainers_HookRunnerPlannedWhenCascadeStopsRunningReplica
// verifies that a replica reported running in the observed-state snapshot,
// but already scheduled for a stop elsewhere in the plan (here, a
// restart: true depends_on cascade off a recreated parent), is not counted
// as "kept running": it will not actually be running by the time the start
// phase evaluates pre_start, so a fresh runner must still be planned
// (docker-agent review on #14221 — the observed state is a snapshot from
// before this plan ran, and stoppedByPlan is the source of truth for what
// survives it).
func TestReconcileContainers_HookRunnerPlannedWhenCascadeStopsRunningReplica(t *testing.T) {
	parent := types.ServiceConfig{Name: "parent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Image: "alpine"}}
	dependent := types.ServiceConfig{
		Name: "dependent", Scale: intPtr(1),
		ContainerSpec: types.ContainerSpec{Image: "alpine"},
		WorkloadSpec: types.WorkloadSpec{
			DependsOn: types.DependsOnConfig{"parent": {Condition: types.ServiceConditionStarted, Restart: true, Required: true}},
		},
		PreStart: []types.PreStartHook{{}},
	}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"parent": parent, "dependent": dependent},
	}
	observed := parentDependentObserved(t, parent, dependent)
	observed.Containers["parent"][0].ConfigHash = "stale_parent_hash"
	observed.Containers["parent"][0].Summary.Labels[api.ConfigHashLabel] = "stale_parent_hash"
	observed.HookContainers = map[string][]observedContainer{}

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	planStr := plan.String()
	assert.Assert(t, strings.Contains(planStr, "service:dependent:1, StopContainer"), "dependent must be stopped by the cascade:\n%s", planStr)
	assert.Assert(t, strings.Contains(planStr, "hook:dependent:pre_start:0, CreateHookContainer"), "a runner must still be planned for the stopped-by-cascade dependent:\n%s", planStr)
}

// TestReconcileContainers_MultipleParents_EitherTriggersCascade guards
// parentNamespaceRecreated against a future refactor that early-returns on a
// non-matching parent: a dependent sharing namespace with two parents must
// cascade-recreate when either parent is scheduled for recreation.
func TestReconcileContainers_MultipleParents_EitherTriggersCascade(t *testing.T) {
	netParent := types.ServiceConfig{Name: "netparent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Image: "alpine"}}
	volParent := types.ServiceConfig{Name: "volparent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Image: "alpine"}}
	dependent := types.ServiceConfig{
		Name: "dependent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{
			Image:       "alpine",
			NetworkMode: "service:netparent",
			VolumesFrom: []string{"volparent"},
		}, WorkloadSpec: types.WorkloadSpec{
			// Mirrors what compose-go's normalizer injects for namespace-sharing
			// references, so the dependency graph orders parents before dependent.
			DependsOn: types.DependsOnConfig{
				"netparent": {Condition: types.ServiceConditionStarted, Restart: true, Required: true},
				"volparent": {Condition: types.ServiceConditionStarted, Restart: true, Required: true},
			},
		},
	}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"netparent": netParent, "volparent": volParent, "dependent": dependent},
	}

	// Build a containersByService map containing both parents so the
	// dependent's resolved hash can be computed.
	parents := map[string]Containers{
		"netparent": {container.Summary{ID: "netparent_id", Labels: map[string]string{api.ServiceLabel: "netparent"}}},
		"volparent": {container.Summary{ID: "volparent_id", Labels: map[string]string{api.ServiceLabel: "volparent"}}},
	}
	dependentHash := mustResolvedServiceHash(t, dependent, parents)

	makeObserved := func(staleService string) *observedState {
		obs := &observedState{
			ProjectName: "myproject",
			Containers:  map[string][]observedContainer{},
			Networks:    map[string][]observedNetwork{},
			Volumes:     map[string][]observedVolume{},
		}
		for name, svc := range map[string]types.ServiceConfig{"netparent": netParent, "volparent": volParent} {
			hash := mustServiceHash(t, svc)
			if name == staleService {
				hash = "stale"
			}
			obs.Containers[name] = []observedContainer{{
				ID: name + "_id", Number: 1, State: container.StateRunning, ConfigHash: hash,
				Summary: container.Summary{
					ID: name + "_id", State: container.StateRunning,
					Labels: map[string]string{api.ServiceLabel: name, api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				},
			}}
		}
		obs.Containers["dependent"] = []observedContainer{{
			ID: "dependent_id", Number: 1, State: container.StateRunning, ConfigHash: dependentHash,
			Summary: container.Summary{
				ID: "dependent_id", State: container.StateRunning,
				Labels: map[string]string{api.ServiceLabel: "dependent", api.ContainerNumberLabel: "1", api.ConfigHashLabel: dependentHash},
			},
		}}
		return obs
	}

	for _, staleParent := range []string{"netparent", "volparent"} {
		t.Run("stale_"+staleParent, func(t *testing.T) {
			plan, err := reconcile(t.Context(), project, makeObserved(staleParent), defaultReconcileOptions(), noPrompt)
			assert.NilError(t, err)
			planStr := plan.String()
			assert.Assert(t, strings.Contains(planStr, "service:dependent:1, CreateContainer"), "dependent must cascade-recreate when %s is recreated:\n%s", staleParent, planStr)
		})
	}
}

// TestReconcileContainers_RegularDependsOn_NoCascade ensures the cascade fires
// only for namespace/volume-sharing dependencies, not for plain depends_on.
func TestReconcileContainers_RegularDependsOn_NoCascade(t *testing.T) {
	parent := types.ServiceConfig{Name: "parent", Scale: intPtr(1), ContainerSpec: types.ContainerSpec{Image: "alpine"}}
	dependent := types.ServiceConfig{
		Name: "dependent", Scale: intPtr(1),
		ContainerSpec: types.ContainerSpec{Image: "alpine"},
		WorkloadSpec:  types.WorkloadSpec{DependsOn: types.DependsOnConfig{"parent": {Condition: types.ServiceConditionStarted, Restart: true}}},
	}
	project := &types.Project{
		Name:     "myproject",
		Services: types.Services{"parent": parent, "dependent": dependent},
	}
	observed := parentDependentObserved(t, parent, dependent)
	observed.Containers["parent"][0].ConfigHash = "stale_parent_hash"
	observed.Containers["parent"][0].Summary.Labels[api.ConfigHashLabel] = "stale_parent_hash"

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)

	planStr := plan.String()
	assert.Assert(t, strings.Contains(planStr, "service:parent:1, CreateContainer"), "parent must be recreated:\n%s", planStr)
	assert.Assert(t, !strings.Contains(planStr, "service:dependent:1, CreateContainer"), "dependent must NOT recreate without namespace sharing:\n%s", planStr)
}

// --- Helpers ---

func mustServiceHash(t *testing.T, svc types.ServiceConfig) string {
	t.Helper()
	h, err := confighash.ServiceHash(svc)
	assert.NilError(t, err)
	return h
}

func mustVolumeHash(t *testing.T, vol types.VolumeConfig) string {
	t.Helper()
	h, err := confighash.VolumeHash(vol)
	assert.NilError(t, err)
	return h
}

func mustNetworkHash(t *testing.T, nw types.NetworkConfig) string {
	t.Helper()
	h, err := confighash.NetworkHash(&nw)
	assert.NilError(t, err)
	return h
}

// mustResolvedServiceHash mirrors what the executor persists at create time:
// the service references are resolved before hashing. Use it to seed
// observedContainer.ConfigHash in tests involving network_mode/ipc/pid:
// service:X or volumes_from: serviceName.
func mustResolvedServiceHash(t *testing.T, svc types.ServiceConfig, containers map[string]Containers) string {
	t.Helper()
	h, err := serviceHashWithResolvedRefs(svc, containers)
	assert.NilError(t, err)
	return h
}

// --- Infrastructure shared with services outside the selection ---
//
// A project narrowed with WithSelectedServices (watch's rebuild, `up --no-deps`)
// keeps the networks and volumes of the whole model but moves the services left
// out of the selection to DisabledServices, whose live containers stay attached.
// Recreating a drifted resource would have to detach those containers too,
// and the plan can't: it only converges the selected services.

// restrictedNetworkProject builds a project narrowed to "web" whose "frontend"
// network (drifted: stale config-hash) is also used by "api", a disabled service
// that has a live container when apiRunning is set.
func restrictedNetworkProject(t *testing.T, apiRunning bool) (*types.Project, *observedState) {
	t.Helper()
	onFrontend := types.ContainerSpec{Networks: map[string]*types.ServiceNetworkConfig{"frontend": {}}}
	web := types.ServiceConfig{Name: "web", Scale: intPtr(1), ContainerSpec: onFrontend}
	apiSvc := types.ServiceConfig{Name: "api", Scale: intPtr(1), ContainerSpec: onFrontend}
	project := &types.Project{
		Name:             "myproject",
		Networks:         types.Networks{"frontend": {Name: "myproject_frontend", Driver: "overlay"}},
		Services:         types.Services{"web": web},
		DisabledServices: types.Services{"api": apiSvc},
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"web": {networkAttachedContainer(t, web, "c1aabbccddee")}},
		Networks: map[string][]observedNetwork{
			"frontend": {{ID: "net1", Name: "myproject_frontend", ConfigHash: "oldhash"}},
		},
		Volumes: map[string][]observedVolume{},
	}
	if apiRunning {
		observed.Containers["api"] = []observedContainer{networkAttachedContainer(t, apiSvc, "c2aabbccddee")}
	}
	return project, observed
}

// A drifted network still attached to a container of a service outside the
// selection is left alone, with a warning: removing it would fail with
// "network in use".
func TestReconcileNetworks_DivergedUsedOutsideSelectionIsKept(t *testing.T) {
	project, observed := restrictedNetworkProject(t, true)

	hook := logrustest.NewGlobal()
	t.Cleanup(hook.Reset)
	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())

	var warned bool
	for _, e := range hook.AllEntries() {
		warned = warned || (e.Level == logrus.WarnLevel && strings.Contains(e.Message, `"myproject_frontend"`) && strings.Contains(e.Message, "api"))
	}
	assert.Assert(t, warned, "expected a warning naming the network and the service keeping it in use")
}

// A disabled service with no live container holds nothing: the drifted network
// is recreated as usual.
func TestReconcileNetworks_DivergedDisabledServiceWithoutContainerDoesNotBlock(t *testing.T) {
	project, observed := restrictedNetworkProject(t, false)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, network frontend config changed
[1] -> #2 service:web:1, DisconnectNetwork, network frontend recreate
[2] -> #3 network:frontend, RemoveNetwork, config hash diverged
[3] -> #4 network:frontend, CreateNetwork, recreate after config change
[4] -> #5 service:web:1, ConnectNetwork, network frontend recreate
`)+"\n")
}

// reconcileWarnings runs reconcile and returns the plan with the warnings it logged.
func reconcileWarnings(t *testing.T, project *types.Project, observed *observedState) (*planning.Plan, []string) {
	t.Helper()
	hook := logrustest.NewGlobal()
	t.Cleanup(hook.Reset)
	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
	assert.NilError(t, err)
	var warnings []string
	for _, e := range hook.AllEntries() {
		if e.Level == logrus.WarnLevel {
			warnings = append(warnings, e.Message)
		}
	}
	return plan, warnings
}

// A drifted network that a container the plan doesn't disconnect is attached to
// (a `docker run` container, another project, a running `compose run`) can't be
// removed: it is left alone with a warning, before anything is stopped.
func TestReconcileNetworks_DivergedHeldByForeignEndpointIsKept(t *testing.T) {
	project, observed := restrictedNetworkProject(t, false)
	observed.Networks["frontend"][0].Endpoints = map[string]network.EndpointResource{
		"c1aabbccddee": {Name: "myproject-web-1"},
		"f0f0f0f0f0f0": {Name: "rvn-other"},
	}

	plan, warnings := reconcileWarnings(t, project, observed)

	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
	assert.Equal(t, len(warnings), 1, "warnings: %v", warnings)
	assert.Assert(t, strings.Contains(warnings[0], `"myproject_frontend"`) && strings.Contains(warnings[0], "rvn-other"), warnings[0])
	assert.Assert(t, !strings.Contains(warnings[0], "myproject-web-1"), "the managed container must not be named: %s", warnings[0])
}

// A project container the plan doesn't manage (here an orphan: it carries the
// project label) holds the network just the same: what matters is the set of
// containers the plan disconnects, not the project label.
func TestReconcileNetworks_DivergedHeldByUnmanagedProjectContainerIsKept(t *testing.T) {
	project, observed := restrictedNetworkProject(t, false)
	observed.Networks["frontend"][0].Endpoints = map[string]network.EndpointResource{
		"c1aabbccddee": {Name: "myproject-web-1"},
		"c9aabbccddee": {Name: "myproject-old-1"},
	}
	observed.Orphans = []observedContainer{{ID: "c9aabbccddee", Name: "myproject-old-1", State: container.StateRunning}}

	plan, warnings := reconcileWarnings(t, project, observed)

	assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())
	assert.Equal(t, len(warnings), 1, "warnings: %v", warnings)
	assert.Assert(t, strings.Contains(warnings[0], "myproject-old-1"), warnings[0])
}

// Endpoints that are all containers the plan disconnects don't block the
// recreation.
func TestReconcileNetworks_DivergedHeldOnlyByManagedContainersIsRecreated(t *testing.T) {
	project, observed := restrictedNetworkProject(t, false)
	observed.Networks["frontend"][0].Endpoints = map[string]network.EndpointResource{
		"c1aabbccddee": {Name: "myproject-web-1"},
	}

	plan, warnings := reconcileWarnings(t, project, observed)

	assert.Equal(t, len(warnings), 0, "warnings: %v", warnings)
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, network frontend config changed
[1] -> #2 service:web:1, DisconnectNetwork, network frontend recreate
[2] -> #3 network:frontend, RemoveNetwork, config hash diverged
[3] -> #4 network:frontend, CreateNetwork, recreate after config change
[4] -> #5 service:web:1, ConnectNetwork, network frontend recreate
`)+"\n")
}

// A rename never removes the live network, so a foreign endpoint on the old one
// is of no concern: the best-effort cleanup is planned as before.
func TestReconcileNetworks_RenamedWithForeignEndpointIsMigrated(t *testing.T) {
	project, observed := restrictedNetworkProject(t, false)
	observed.Networks["frontend"][0].Endpoints = map[string]network.EndpointResource{
		"c1aabbccddee": {Name: "myproject-web-1"},
		"f0f0f0f0f0f0": {Name: "rvn-other"},
	}
	project.Networks["frontend"] = types.NetworkConfig{Name: "myproject_frontend_v2", Driver: "overlay"}

	plan, warnings := reconcileWarnings(t, project, observed)

	assert.Equal(t, len(warnings), 0, "warnings: %v", warnings)
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, network frontend config changed
[1] -> #2 service:web:1, DisconnectNetwork, network frontend recreate
[2] -> #3 network:frontend, RemoveNetwork, renamed (best-effort cleanup)
[] -> #4 network:frontend, CreateNetwork, renamed
[2,4] -> #5 service:web:1, ConnectNetwork, network frontend recreate
`)+"\n")
}

// restrictedVolumeProject builds a project narrowed to "web" whose "data" volume
// (drifted) is also mounted by "worker", a disabled service that has a live
// container when workerRunning is set. viaVolumesFrom makes worker inherit the
// mount from web (volumes_from) instead of declaring it.
func restrictedVolumeProject(t *testing.T, workerRunning, viaVolumesFrom bool) (*types.Project, *observedState) {
	t.Helper()
	vol := types.VolumeConfig{Name: "myproject_data", Driver: "local"}
	mounts := types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{{Source: "data", Type: "volume"}}}
	web := types.ServiceConfig{Name: "web", Scale: intPtr(1), ContainerSpec: mounts}
	worker := types.ServiceConfig{Name: "worker", Scale: intPtr(1), ContainerSpec: mounts}
	if viaVolumesFrom {
		worker.ContainerSpec = types.ContainerSpec{VolumesFrom: []string{"web"}}
	}
	project := &types.Project{
		Name:             "myproject",
		Volumes:          types.Volumes{"data": vol},
		Services:         types.Services{"web": web},
		DisabledServices: types.Services{"worker": worker},
	}
	newObserved := func(svc types.ServiceConfig, id string) observedContainer {
		hash := mustServiceHash(t, svc)
		return observedContainer{
			ID: id, Number: 1, State: container.StateRunning, ConfigHash: hash,
			Summary: container.Summary{
				ID: id, State: container.StateRunning,
				Labels: map[string]string{api.ServiceLabel: svc.Name, api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
				Mounts: []container.MountPoint{{Type: "volume", Name: vol.Name}},
			},
		}
	}
	observed := &observedState{
		ProjectName: "myproject",
		Containers:  map[string][]observedContainer{"web": {newObserved(web, "web-1")}},
		Networks:    map[string][]observedNetwork{},
		Volumes:     map[string][]observedVolume{"data": {{Name: vol.Name, ConfigHash: "oldhash"}}},
	}
	if workerRunning {
		observed.Containers["worker"] = []observedContainer{newObserved(worker, "worker-1")}
	}
	return project, observed
}

// A drifted volume still mounted by a container outside the selection is left
// alone, and the user is not asked to destroy its data: the removal could not
// succeed while that container references it.
func TestReconcileVolumes_DivergedUsedOutsideSelectionIsKept(t *testing.T) {
	for name, viaVolumesFrom := range map[string]bool{"direct mount": false, "volumes_from": true} {
		t.Run(name, func(t *testing.T) {
			project, observed := restrictedVolumeProject(t, true, viaVolumesFrom)

			hook := logrustest.NewGlobal()
			t.Cleanup(hook.Reset)
			plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), noPrompt)
			assert.NilError(t, err)
			assert.Assert(t, plan.IsEmpty(), "unexpected plan:\n%s", plan.String())

			var warned bool
			for _, e := range hook.AllEntries() {
				warned = warned || (e.Level == logrus.WarnLevel && strings.Contains(e.Message, `"myproject_data"`) && strings.Contains(e.Message, "worker"))
			}
			assert.Assert(t, warned, "expected a warning naming the volume and the service keeping it in use")
		})
	}
}

// A disabled service with no live container holds nothing: the usual prompt
// and recreation apply.
func TestReconcileVolumes_DivergedDisabledServiceWithoutContainerDoesNotBlock(t *testing.T) {
	project, observed := restrictedVolumeProject(t, false, false)

	plan, err := reconcile(t.Context(), project, observed, defaultReconcileOptions(), yesPrompt)
	assert.NilError(t, err)
	assert.Equal(t, plan.String(), strings.TrimSpace(`
[] -> #1 service:web:1, StopContainer, mounted volume config changed
[1] -> #2 service:web:1, RemoveContainer, mounted volume config changed
[2] -> #3 volume:data, RemoveVolume, config hash diverged
[3] -> #4 volume:data, CreateVolume, recreate after config change
[4] -> #5 service:web:1, CreateContainer, no existing container
`)+"\n")
}

// A rebuild narrows the project to the rebuilt service and its dependents:
// the services left out must stay out of the plan altogether, however far
// they drifted, and out of the orphans --remove-orphans would clean.
func TestReconcile_SelectionLeavesOtherServicesUntouched(t *testing.T) {
	web := types.ServiceConfig{Name: "web", Scale: intPtr(1)}
	worker := types.ServiceConfig{Name: "worker", Scale: intPtr(1)}
	worker.DependsOn = types.DependsOnConfig{"web": {Condition: types.ServiceConditionStarted, Required: true}}
	apiSvc := types.ServiceConfig{Name: "api", Scale: intPtr(1)}
	full := &types.Project{
		Name:     "myproject",
		Services: types.Services{"web": web, "worker": worker, "api": apiSvc},
	}
	project, err := full.WithSelectedServices([]string{"web"}, types.IncludeDependents)
	assert.NilError(t, err)
	assert.DeepEqual(t, project.ServiceNames(), []string{"web", "worker"})
	assert.DeepEqual(t, project.DisabledServiceNames(), []string{"api"})

	observed := &observedState{
		ProjectName: "myproject",
		Containers: map[string][]observedContainer{
			"web":    {runningContainer(t, web, "c1aabbccddee")},
			"worker": {runningContainer(t, worker, "c2aabbccddee")},
			"api":    {runningContainer(t, apiSvc, "c3aabbccddee")},
		},
		Networks: map[string][]observedNetwork{},
		Volumes:  map[string][]observedVolume{},
	}

	// force recreate rebuilds every service of the plan: api would be
	// recreated too if the narrowing ever stopped keeping it out
	opts := defaultReconcileOptions()
	opts.Recreate = api.RecreateForce
	opts.RemoveOrphans = true
	plan, err := reconcile(t.Context(), project, observed, opts, noPrompt)
	assert.NilError(t, err)

	recreated := map[string]bool{}
	for _, node := range plan.Nodes {
		assert.Assert(t, !strings.HasPrefix(node.Operation.ResourceID, "service:api:") && !strings.HasPrefix(node.Operation.ResourceID, "orphan:"),
			"a service outside the selection must not be touched:\n%s", plan.String())
		recreated[node.Operation.ResourceID] = true
	}
	assert.Assert(t, recreated["service:web:1"], "the selected service must be recreated:\n%s", plan.String())
	assert.Assert(t, recreated["service:worker:1"], "a dependent of the selected service must be recreated too:\n%s", plan.String())
}

func runningContainer(t *testing.T, svc types.ServiceConfig, id string) observedContainer {
	t.Helper()
	hash := mustServiceHash(t, svc)
	return observedContainer{
		ID: id, Number: 1, State: container.StateRunning, ConfigHash: hash,
		Summary: container.Summary{
			ID: id, State: container.StateRunning,
			Labels: map[string]string{api.ServiceLabel: svc.Name, api.ContainerNumberLabel: "1", api.ConfigHashLabel: hash},
		},
	}
}
