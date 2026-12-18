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
	"cmp"
	"container/heap"
	"context"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
	mmount "github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/sirupsen/logrus"

	"github.com/docker/compose/v5/internal/confighash"
	"github.com/docker/compose/v5/internal/depgraph"
	"github.com/docker/compose/v5/internal/naming"
	"github.com/docker/compose/v5/internal/planning"
	"github.com/docker/compose/v5/pkg/api"
)

// toReconcileOptions maps api.CreateOptions to ReconcileOptions.
func toReconcileOptions(options api.CreateOptions) ReconcileOptions {
	return ReconcileOptions{
		Services:             options.Services,
		Recreate:             options.Recreate,
		RecreateDependencies: options.RecreateDependencies,
		Inherit:              options.Inherit,
		Timeout:              options.Timeout,
		RemoveOrphans:        options.RemoveOrphans,
		SkipProviders:        options.SkipProviders,
	}
}

// ReconcileScope selects which lifecycle phases the plan covers. The zero
// value plans the Create phase only — the historical behavior, and what
// `compose create` keeps using. ScopeCreateStart adds the Start phase to the
// same plan; ScopeStart plans starting the observed containers without
// converging them first; ScopeStop plans stopping the observed containers of
// the targeted services, and nothing else; ScopeRestart plans restarting the
// observed containers of every service of the project it is given; ScopeDown
// plans removing the observed containers of the targeted services and their
// dependents, and the orphans, then the networks, jobs, images and volumes of the
// project that were observed for it.
type ReconcileScope int

// plansCreatePhase reports whether the scope covers the create phase
// (networks, volumes, container convergence); plansStartPhase whether it
// covers the start phase; plansStopPhase whether it is the stop of the
// targeted services; plansRestartPhase whether it is the restart of the
// services of the project; plansDownPhase whether it is the teardown of the
// targeted services. Named positively — the enum reads poorly through
// negations.
func (s ReconcileScope) plansCreatePhase() bool  { return s == ScopeCreate || s == ScopeCreateStart }
func (s ReconcileScope) plansStartPhase() bool   { return s == ScopeStart || s == ScopeCreateStart }
func (s ReconcileScope) plansStopPhase() bool    { return s == ScopeStop }
func (s ReconcileScope) plansRestartPhase() bool { return s == ScopeRestart }
func (s ReconcileScope) plansDownPhase() bool    { return s == ScopeDown }

const (
	ScopeCreate ReconcileScope = iota
	ScopeCreateStart
	ScopeStart
	ScopeStop
	ScopeRestart
	ScopeDown
)

// ReconcileOptions controls how the reconciler compares desired and observed state.
type ReconcileOptions struct {
	Scope                ReconcileScope // lifecycle phases to plan; zero = Create only
	Services             []string       // targeted services (empty = all)
	Recreate             string         // "diverged", "force", "never" for targeted services
	RecreateDependencies string         // same for non-targeted services
	Inherit              bool           // inherit anonymous volumes on recreate
	Timeout              *time.Duration // for stop operations
	RemoveOrphans        bool
	RemoveVolumes        bool // ScopeDown: also remove the anonymous volumes of the containers it removes
	SkipProviders        bool
}

// reconciler compares a types.Project (desired state) with an observedState
// (actual state) and produces a Plan — a DAG of atomic operations.
type reconciler struct {
	project  *types.Project
	observed *observedState
	options  ReconcileOptions
	// prompt interacts with the user to confirm destructive decisions taken
	// while building the plan. Today its only consumer is reconcileVolumes,
	// which asks for confirmation before scheduling the recreation of a volume
	// whose configuration has diverged (an operation that loses the volume's
	// data), unless the volume is declared x-disposable (and --no-recreate is not
	// set). Network recreation is not gated: it is not destructive.
	prompt Prompt
	plan   *planning.Plan

	// networkNodes and volumeNodes track the last plan node for each
	// network/volume, so container creation nodes can depend on them.
	networkNodes map[string]*planning.PlanNode // compose network key → create node
	volumeNodes  map[string]*planning.PlanNode // compose volume key → create node
	// serviceNodes tracks the last plan node per service, so dependent
	// services can order their operations after dependencies.
	serviceNodes map[string]*planning.PlanNode
	// containerNodes tracks, per service then replica number, the
	// create-phase node that materializes that container (creation,
	// recreation, or the exceptional-state restart), so start-phase nodes
	// can depend on it and resolve their target from its result.
	containerNodes map[string]map[int]*planning.PlanNode
	// startChainEnds tracks the nodes ending each service's start-phase
	// visit: the last node of the replica chain, or — when nothing had to
	// start — the dependency prerequisites the visit still evaluated. What a
	// service_started dependent (or a wait node) hooks onto, matching
	// InDependencyOrder semantics: a dependent's visit begins only once the
	// dependency's whole visit (waits included) completed.
	startChainEnds map[string][]*planning.PlanNode
	// stopEnds tracks, per service, the nodes ending its stop (ScopeStop):
	// what a service it depends on waits for before it is stopped itself. A
	// service that is not stopped, or has nothing to stop, hands on the nodes of
	// the services depending on it, so the order holds across it.
	stopEnds map[string][]*planning.PlanNode
	// teardownEnds are the nodes ending the teardown of the services targeted by
	// a ScopeDown plan: what the removal of the orphans waits for. The plugin of
	// a provider service is one of them, on purpose: down has always finished
	// with the services, plugins included, before it removes the orphans, and a
	// failing plugin stops it before the orphans.
	teardownEnds []*planning.PlanNode
	// removedContainers records, by container ID, the removal ScopeDown planned
	// for it, so that it is planned once.
	removedContainers map[string]*planning.PlanNode
	// waitNodes deduplicates OpWaitCondition nodes per (service, condition):
	// several dependents awaiting the same condition share one node, like
	// networkNodes deduplicates network creations.
	waitNodes map[string]*planning.PlanNode
	// dependencyGraph memoizes NewGraph(project, ServiceStopped): both
	// reconcileContainers and planStartPhase need the same dependency-ordered
	// walk within one reconcile() call. Safe to share — visitInDependencyOrder
	// tracks visited state locally per call and never mutates the graph, and
	// r.project is never reassigned between the two calls.
	dependencyGraph *depgraph.Graph
	// removedByPlan records replicas the create phase condemns (scale-down
	// stop+remove): the start phase must never plan a start for them — only
	// what survives the convergence is started.
	removedByPlan map[string]bool
	// hookRunnerNodes records, per service, the create-phase nodes that
	// materialize the pre_start hook runners, so the start-phase RunPreStart
	// node can depend on them — the executor must never run the hooks before
	// their runners exist.
	hookRunnerNodes map[string][]*planning.PlanNode
	// stoppedByPlan records containers already stopped by an earlier stage
	// of the plan (typically planRecreateNetwork) so that downstream stages
	// can chain on the existing OpStopContainer instead of emitting a second
	// one against an already-stopped container.
	stoppedByPlan map[string]*planning.PlanNode // container ID → existing Stop node

	// connectNodes records the OpConnectNetwork nodes emitted for a container by
	// planRecreateNetworks (reconnecting it to a freshly recreated network). If
	// reconcileContainers later recreates the same container, its RemoveContainer
	// must wait for these reconnects so they don't race the removal.
	connectNodes map[string][]*planning.PlanNode // container ID → reconnect nodes

	// recreatedServices is the set of services with at least one container
	// scheduled for recreation in the current plan. Services iterate in
	// dependency order, so by the time a dependent is evaluated, all its
	// parents are final — read by parentNamespaceRecreated to cascade
	// recreates to dependents that would otherwise hold stale
	// "container:<old_id>" references.
	recreatedServices map[string]bool

	// observedContainersByService memoizes observedState.containersByService()
	// (an O(services * containers) build) for expectedConfigHash, which is
	// called once per service.
	observedContainersByService map[string]Containers

	// resolvedNetworks/resolvedVolumes hold the single live resource selected per
	// compose key from the (possibly multi-valued) observed state — see
	// resolveObserved. All reconcile logic reads these, never observed.Networks/
	// observed.Volumes directly, so selection happens exactly once.
	resolvedNetworks map[string]observedNetwork
	resolvedVolumes  map[string]observedVolume
}

// reconcile is the main entry point: it builds a Plan from desired vs observed state.
// The prompt function is consulted while planning to confirm destructive
// decisions (see the reconciler.prompt field).
func reconcile(ctx context.Context, project *types.Project, observed *observedState, options ReconcileOptions, prompt Prompt) (*planning.Plan, error) {
	r := &reconciler{
		project:                     project,
		observed:                    observed,
		options:                     options,
		prompt:                      prompt,
		plan:                        &planning.Plan{},
		networkNodes:                map[string]*planning.PlanNode{},
		volumeNodes:                 map[string]*planning.PlanNode{},
		serviceNodes:                map[string]*planning.PlanNode{},
		containerNodes:              map[string]map[int]*planning.PlanNode{},
		startChainEnds:              map[string][]*planning.PlanNode{},
		stopEnds:                    map[string][]*planning.PlanNode{},
		removedContainers:           map[string]*planning.PlanNode{},
		waitNodes:                   map[string]*planning.PlanNode{},
		removedByPlan:               map[string]bool{},
		stoppedByPlan:               map[string]*planning.PlanNode{},
		hookRunnerNodes:             map[string][]*planning.PlanNode{},
		connectNodes:                map[string][]*planning.PlanNode{},
		recreatedServices:           map[string]bool{},
		observedContainersByService: observed.containersByService(),
	}

	r.resolveObserved()

	if options.Scope.plansCreatePhase() {
		if err := r.reconcileNetworks(); err != nil {
			return nil, err
		}

		if err := r.reconcileVolumes(ctx); err != nil {
			return nil, err
		}

		if err := r.reconcileContainers(); err != nil {
			return nil, err
		}

		if r.options.RemoveOrphans {
			r.reconcileOrphans()
		}
	}

	if options.Scope.plansStartPhase() {
		if err := r.planStartPhase(); err != nil {
			return nil, err
		}
	}

	if options.Scope.plansStopPhase() {
		if err := r.planStopPhase(); err != nil {
			return nil, err
		}
	}

	if options.Scope.plansRestartPhase() {
		if err := r.planRestartPhase(); err != nil {
			return nil, err
		}
	}

	if options.Scope.plansDownPhase() {
		if err := r.planDownPhase(); err != nil {
			return nil, err
		}
	}

	return r.plan, nil
}

// resolveObserved selects, for every declared network and volume, the single
// live resource that matches it best (see selectNetwork/selectVolume) and stores
// it in resolvedNetworks/resolvedVolumes — the only observed views the rest of
// the reconciler reads. Extra live resources sharing a compose key (typically a
// leftover after a rename) are reported as orphans: they are left untouched —
// removing them could drop data or break unrelated workloads — but the user is
// warned so they can clean up, and selection stays deterministic across runs.
func (r *reconciler) resolveObserved() {
	r.resolvedNetworks = make(map[string]observedNetwork, len(r.project.Networks))
	for _, key := range slices.Sorted(maps.Keys(r.project.Networks)) {
		selected, orphans, ok := r.observed.selectNetwork(key, r.project.Networks[key].Name)
		if !ok {
			continue
		}
		r.resolvedNetworks[key] = selected
		for _, o := range orphans {
			logrus.Warnf("network %q (id %s) carries the compose label %q but does not match the compose file (using %q); "+
				"it is left untouched — remove it manually if it is no longer needed", o.Name, o.ID, key, selected.Name)
		}
	}
	r.resolvedVolumes = make(map[string]observedVolume, len(r.project.Volumes))
	for _, key := range slices.Sorted(maps.Keys(r.project.Volumes)) {
		selected, orphans, ok := r.observed.selectVolume(key, r.project.Volumes[key].Name)
		if !ok {
			continue
		}
		r.resolvedVolumes[key] = selected
		for _, o := range orphans {
			logrus.Warnf("volume %q carries the compose label %q but does not match the compose file (using %q); "+
				"it is left untouched — remove it manually if it is no longer needed", o.Name, key, selected.Name)
		}
	}
}

// reconcileNetworks plans the network lifecycle: creation of missing networks
// and, for networks whose configuration has diverged from the live resource,
// recreation. Unlike volumes, recreating a network is not destructive, so no
// user confirmation is required.
//
// Divergence is detected by comparing confighash.NetworkHash(desired) with the config-hash
// persisted on the live network (observed.ConfigHash). A network with no
// recorded hash (e.g. created by an older Compose or manually) is left
// untouched: without a recorded hash there is no reliable way to tell
// configuration drift apart from deliberate manual setup.
//
// A rename (observed.Name != desired.Name) also diverges the hash — NetworkHash
// includes the name — and is handled by the same recreation path: the old
// network is removed and the new one created, migrating attached containers onto
// it. Networks carry no data, so removing the previous network (rather than
// leaving it dangling) is safe and keeps subsequent runs deterministic.
//
// A same-name recreation is skipped, before anything is stopped, with one warning
// per network and command, while a container the plan doesn't disconnect holds the
// network (see foreignEndpoints): the removal would fail after the stop.
func (r *reconciler) reconcileNetworks() error {
	var diverged []string
	for _, key := range slices.Sorted(maps.Keys(r.project.Networks)) {
		desired := r.project.Networks[key]
		if desired.External {
			continue
		}
		observed, exists := r.resolvedNetworks[key]
		if !exists {
			r.planCreateNetwork(key, &desired, "not found")
			continue
		}
		changed, err := networkDiverged(&desired, observed)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		// A rename never removes the live network (see planRecreateNetworks);
		// a same-name divergence does, and can't while a container the plan
		// doesn't manage is still attached.
		if observed.Name == desired.Name {
			if held := r.heldOutsideSelection(networkConsumers(r.project.AllServices(), key)); len(held) > 0 {
				logrus.Warnf("network %q config has changed but it is still used by %s, outside the current service selection: not recreated. "+
					"Run the command on the whole project to apply the change", desired.Name, strings.Join(held, ", "))
				continue
			}
			if foreign := r.foreignEndpoints(key, observed); len(foreign) > 0 {
				logrus.Warnf("network %q config has changed but it is still used by %s: not recreated. "+
					"Stop or disconnect them to apply the change", desired.Name, attachedContainerNames(foreign))
				continue
			}
		}
		diverged = append(diverged, key)
	}
	r.planRecreateNetworks(diverged)
	return nil
}

// networkDiverged reports whether the live network's recorded config-hash
// differs from the desired one. A network with no recorded hash (not created by
// Compose) never diverges.
func networkDiverged(desired *types.NetworkConfig, observed observedNetwork) (bool, error) {
	if observed.ConfigHash == "" {
		return false, nil
	}
	expected, err := confighash.NetworkHash(desired)
	if err != nil {
		return false, err
	}
	return observed.ConfigHash != expected, nil
}

// foreignEndpoints returns the endpoints of the observed network that belong to
// a container the plan doesn't disconnect from it: a container started outside
// Compose, one of another project, a running `compose run`, or any of this
// project's that the plan leaves alone. Removing the network would fail on them.
func (r *reconciler) foreignEndpoints(key string, observed observedNetwork) map[string]network.EndpointResource {
	foreign := maps.Clone(observed.Endpoints)
	for _, oc := range r.containersForServices(r.servicesUsingNetwork(key)) {
		delete(foreign, oc.ID)
	}
	return foreign
}

// planCreateNetwork adds a single CreateNetwork node and records it for dependency tracking.
func (r *reconciler) planCreateNetwork(key string, networkConfig *types.NetworkConfig, cause string) {
	r.networkNodes[key] = r.plan.AddNode(planning.Operation{
		Type:       planning.OpCreateNetwork,
		ResourceID: "network:" + key,
		Cause:      cause,
		Name:       networkConfig.Name,
		Network:    networkConfig,
	}, "")
}

// planRecreateNetworks adds, for each diverged network, the sequence:
//
//	stop containers → disconnect containers → remove network → create network → connect containers
//
// Attached containers must be disconnected before the network can be removed
// (Docker refuses to remove a network with active endpoints) and are reconnected
// to the fresh network afterwards — they keep their identity and are not
// recreated: a network definition change alone is not a reason to lose
// container state.
//
// Stops are deduplicated through stoppedByPlan so a container attached to several
// diverged networks (or later recreated by reconcileContainers) is stopped once.
// Each reconnect is recorded in connectNodes so that, should reconcileContainers
// recreate the container for an unrelated reason, its removal is ordered after
// the reconnect instead of racing it.
func (r *reconciler) planRecreateNetworks(keys []string) {
	for _, key := range keys {
		observed := r.resolvedNetworks[key]
		desired := r.project.Networks[key]
		containers := r.containersForServices(r.servicesUsingNetwork(key))

		// Stop every container, then disconnect those still attached: one that a
		// previous run already detached (and failed to reconnect) can't be
		// disconnected again. detachNodes[i] is the node after which containers[i]
		// has left the old network.
		var detachNodes []*planning.PlanNode
		for i := range containers {
			oc := &containers[i]
			resID := serviceReplicaID(oc.Summary.Labels[api.ServiceLabel], oc.Number)
			stopNode, alreadyStopped := r.stoppedByPlan[oc.ID]
			if !alreadyStopped {
				stopNode = r.planStop(planning.Operation{
					Type:       planning.OpStopContainer,
					ResourceID: resID,
					Cause:      fmt.Sprintf("network %s config changed", key),
					Container:  &oc.Summary,
					Timeout:    r.options.Timeout,
				})
				r.stoppedByPlan[oc.ID] = stopNode
			}
			detachNode := stopNode
			if oc.ConnectedNetworks[observed.Name] != "" {
				detachNode = r.plan.AddNode(planning.Operation{
					Type:       planning.OpDisconnectNetwork,
					ResourceID: resID,
					Cause:      fmt.Sprintf("network %s recreate", key),
					Container:  &oc.Summary,
					Name:       observed.Name,
				}, "", stopNode)
			}
			detachNodes = append(detachNodes, detachNode)
		}

		// A rename (the live network has a different name than desired) does not
		// require removing the old network: the new one has a distinct name, so
		// it is created independently and the old removal becomes best-effort
		// cleanup — skipped with a warning if the network is still in use by
		// non-Compose containers, instead of blocking the whole operation. A
		// same-name divergence, on the other hand, must remove the old network
		// before the new one can be created.
		rename := observed.Name != desired.Name
		removeCause := "config hash diverged"
		createCause := "recreate after config change"
		if rename {
			removeCause = "renamed (best-effort cleanup)"
			createCause = "renamed"
		}

		removeNode := r.plan.AddNode(planning.Operation{
			Type:       planning.OpRemoveNetwork,
			ResourceID: "network:" + key,
			Cause:      removeCause,
			Name:       observed.Name,
			BestEffort: rename,
		}, "", detachNodes...)

		var createDeps []*planning.PlanNode
		if !rename {
			createDeps = []*planning.PlanNode{removeNode}
		}
		createNode := r.plan.AddNode(planning.Operation{
			Type:       planning.OpCreateNetwork,
			ResourceID: "network:" + key,
			Cause:      createCause,
			Name:       desired.Name,
			Network:    &desired,
		}, "", createDeps...)
		r.networkNodes[key] = createNode

		// Reconnect every attached container to the fresh network. On a rename the
		// reconnect also waits for the container to be disconnected from the old
		// network first (on a same-name recreate that ordering already holds
		// transitively through remove → create). The service, replica number and
		// network key let the executor give the endpoint the settings it got at
		// creation.
		for i := range containers {
			oc := &containers[i]
			serviceName := oc.Summary.Labels[api.ServiceLabel]
			resID := serviceReplicaID(serviceName, oc.Number)
			serviceCopy := r.project.Services[serviceName]
			deps := []*planning.PlanNode{createNode}
			if rename {
				deps = append(deps, detachNodes[i])
			}
			connectNode := r.plan.AddNode(planning.Operation{
				Type:       planning.OpConnectNetwork,
				ResourceID: resID,
				Cause:      fmt.Sprintf("network %s recreate", key),
				Service:    &serviceCopy,
				Container:  &oc.Summary,
				Number:     oc.Number,
				Name:       desired.Name,
				NetworkKey: key,
			}, "", deps...)
			r.connectNodes[oc.ID] = append(r.connectNodes[oc.ID], connectNode)
		}
	}
}

// reconcileVolumes plans the volume lifecycle: creation of missing volumes and,
// for volumes whose configuration has diverged from the live resource,
// recreation — gated on user confirmation because it destroys the volume's data
// (unless the volume is x-disposable, see below).
//
// Divergence is detected by comparing confighash.VolumeHash(desired) with the config-hash
// persisted on the live volume (observed.ConfigHash). A volume with no recorded
// hash (e.g. created by an older Compose) is left untouched: without a
// recorded hash there is no reliable way to tell configuration drift apart
// from deliberate manual setup, and volumes carry data.
//
// A volume tagged with the experimental x-disposable extension skips the
// confirmation prompt: the author asserts recreating it never loses data
// that matters, so the divergence is treated as confirmed. Every guard above
// the prompt still applies (no recorded hash, rename, volume held outside the
// selection), and --no-recreate keeps the prompt. The value must be a boolean:
// a quoted string, or an interpolated ${VAR} (always a string), is malformed and
// keeps the prompt. The key is read as an extension: if compose-go ever turns it
// into a real attribute, it is no longer found here and the prompt is kept, which
// is the safe side.
func (r *reconciler) reconcileVolumes(ctx context.Context) error {
	var diverged []string
	for _, key := range slices.Sorted(maps.Keys(r.project.Volumes)) {
		desired := r.project.Volumes[key]
		if desired.External {
			continue
		}
		observed, exists := r.resolvedVolumes[key]
		if !exists {
			r.planCreateVolume(key, &desired, "not found")
			continue
		}
		expected, err := confighash.VolumeHash(desired)
		if err != nil {
			return err
		}
		if observed.ConfigHash == "" || observed.ConfigHash == expected {
			continue
		}
		if observed.Name != desired.Name {
			// The volume was renamed: the live volume matched by label carries a
			// different name, i.e. a distinct Docker resource. A rename is
			// additive — create the new volume and leave the old one (and its
			// data) untouched — instead of prompting to delete data under a
			// name that does not exist yet.
			r.planCreateVolume(key, &desired, "renamed")
			// Rewrite the observed name to the desired one so reconcileContainers
			// detects the mount mismatch and migrates existing containers onto
			// the new volume within the same up, and so later runs match
			// deterministically on the new name rather than split-braining
			// between the two.
			observed.Name = desired.Name
			r.resolvedVolumes[key] = observed
			continue
		}
		// Removing the volume requires removing every container referencing
		// it first: don't ask to destroy its data when the plan can't.
		if held := r.heldOutsideSelection(volumeConsumers(r.project.AllServices(), key)); len(held) > 0 {
			logrus.Warnf("volume %q config has changed but it is still used by %s, outside the current service selection: not recreated. "+
				"Run the command on the whole project to apply the change", desired.Name, strings.Join(held, ", "))
			continue
		}
		var disposable bool
		if _, decodeErr := desired.Extensions.Get("x-disposable", &disposable); decodeErr != nil {
			logrus.Warnf("volume %q: x-disposable must be a boolean, keeping the prompt", desired.Name)
			disposable = false
		}
		// --no-recreate keeps what exists as-is, even when its configuration diverged:
		// the volume is not recreated behind that flag's back, the prompt stays. It
		// is the only case setting both strategies to never: compose watch's initial
		// up only does it for the dependencies, and still recreates a diverged volume.
		disposable = disposable && (r.options.Recreate != api.RecreateNever || r.options.RecreateDependencies != api.RecreateNever)
		confirmed := disposable
		if disposable {
			logrus.Infof("volume %q: recreating without confirmation (x-disposable)", desired.Name)
		} else {
			confirmed, err = r.prompt(
				ctx,
				fmt.Sprintf("Volume %q exists but doesn't match configuration in compose file. Recreate (data will be lost)?", desired.Name),
				false)
			if err != nil {
				return err
			}
		}
		if confirmed {
			diverged = append(diverged, key)
		}
	}
	r.planRecreateVolumes(diverged)
	return nil
}

// planCreateVolume adds a single CreateVolume node and records it for dependency tracking.
func (r *reconciler) planCreateVolume(key string, vol *types.VolumeConfig, cause string) {
	r.volumeNodes[key] = r.plan.AddNode(planning.Operation{
		Type:       planning.OpCreateVolume,
		ResourceID: "volume:" + key,
		Cause:      cause,
		Name:       vol.Name,
		Volume:     vol,
	}, "")
}

// planRecreateVolumes schedules the recreation of the given (confirmed) diverged
// volumes and hands the re-creation of the impacted service containers to
// reconcileContainers. The resulting plan, for each affected container/volume, is:
//
//	stop containers → remove containers → remove volume → create volume → create containers
//
// Containers must be *removed* (not merely stopped) before a volume can be
// removed: Docker refuses to remove a volume still referenced by any container,
// even a stopped one. They are then recreated once the fresh volume exists.
//
// Rather than re-implementing container creation here, the affected services are
// cleared from the observed snapshot: reconcileContainers (which runs next) then
// sees them as absent and schedules fresh containers that depend on the
// CreateVolume node via infrastructureDeps. Marking those services as recreated
// propagates the cascade to namespace/volume-sharing dependents.
//
// Container stops/removes are planned once per container even when a container
// mounts several diverged volumes, and every RemoveVolume waits for all affected
// container removals, so the ordering holds regardless of which service mounts
// which volume.
func (r *reconciler) planRecreateVolumes(keys []string) {
	if len(keys) == 0 {
		return
	}

	// Collect the services (and their containers) mounting any diverged volume.
	serviceSet := map[string]bool{}
	for _, key := range keys {
		for _, serviceName := range r.servicesUsingVolume(key) {
			serviceSet[serviceName] = true
		}
	}
	services := slices.Sorted(maps.Keys(serviceSet))
	containers := r.containersForServices(services)

	// Stop then remove every affected container.
	var removeNodes []*planning.PlanNode
	for i := range containers {
		oc := &containers[i]
		resID := serviceReplicaID(oc.Summary.Labels[api.ServiceLabel], oc.Number)
		stopNode, alreadyStopped := r.stoppedByPlan[oc.ID]
		if !alreadyStopped {
			stopNode = r.planStop(planning.Operation{
				Type:       planning.OpStopContainer,
				ResourceID: resID,
				Cause:      "mounted volume config changed",
				Container:  &oc.Summary,
				Timeout:    r.options.Timeout,
			})
			r.stoppedByPlan[oc.ID] = stopNode
		}
		removeNode := r.plan.AddNode(planning.Operation{
			Type:       planning.OpRemoveContainer,
			ResourceID: resID,
			Cause:      "mounted volume config changed",
			Container:  &oc.Summary,
		}, "", stopNode)
		removeNodes = append(removeNodes, removeNode)
	}

	// Remove then recreate each diverged volume once all affected containers are
	// gone. Record the CreateVolume node so the fresh containers scheduled by
	// reconcileContainers depend on it (via infrastructureDeps).
	for _, key := range keys {
		desired := r.project.Volumes[key]
		removeVolNode := r.plan.AddNode(planning.Operation{
			Type:       planning.OpRemoveVolume,
			ResourceID: "volume:" + key,
			Cause:      "config hash diverged",
			Name:       r.resolvedVolumes[key].Name,
		}, "", removeNodes...)
		createVolNode := r.plan.AddNode(planning.Operation{
			Type:       planning.OpCreateVolume,
			ResourceID: "volume:" + key,
			Cause:      "recreate after config change",
			Name:       desired.Name,
			Volume:     &desired,
		}, "", removeVolNode)
		r.volumeNodes[key] = createVolNode
	}

	// Hand container re-creation to reconcileContainers: cleared services are
	// seen as absent and scheduled fresh (gated on their CreateVolume node via
	// infrastructureDeps), and marking them recreated cascades to
	// namespace/volume-sharing dependents.
	//
	// Only observed.Containers is cleared, not the observedContainersByService
	// snapshot memoized at reconciler init: that snapshot backs config-hash
	// resolution (serviceHashWithResolvedRefs), which must mirror the state the
	// executor hashed against at create time, whereas clearing here is purely a
	// scheduling concern carried by the plan's dependency edges. The two
	// intentionally diverge; do not "fix" one to match the other.
	for _, serviceName := range services {
		r.recreatedServices[serviceName] = true
		r.observed.Containers[serviceName] = nil
	}
}

// servicesUsingNetwork returns the names of services that reference the given
// compose network key, sorted for deterministic plan output.
func (r *reconciler) servicesUsingNetwork(networkKey string) []string {
	return networkConsumers(r.project.Services, networkKey)
}

// networkConsumers returns the names of the given services that reference the
// compose network key, sorted.
func networkConsumers(services types.Services, networkKey string) []string {
	var names []string
	for _, key := range slices.Sorted(maps.Keys(services)) {
		service := services[key]
		if _, ok := service.Networks[networkKey]; ok {
			names = append(names, service.Name)
		}
	}
	return names
}

// heldOutsideSelection filters the given consumers of a network or volume down
// to those the plan doesn't manage (DisabledServices) yet still have a live
// container: they keep the resource in use, and the plan neither detaches nor
// recreates them.
func (r *reconciler) heldOutsideSelection(consumers []string) []string {
	var held []string
	for _, name := range consumers {
		if _, disabled := r.project.DisabledServices[name]; !disabled {
			continue
		}
		if len(r.observed.Containers[name]) > 0 {
			held = append(held, name)
		}
	}
	return held
}

// servicesUsingVolume returns the names of services whose containers reference
// the given compose volume — either by mounting it directly (service.Volumes) or
// by inheriting the mount transitively through volumes_from. Every such service's
// containers must be removed before the volume can be removed: Docker refuses to
// remove a volume still referenced by any container, and volumes_from
// materializes the source's mounts on the target container. Sorted for
// deterministic plan output.
//
// Only volumes_from propagates a *mount* (and therefore a volume reference);
// network_mode/ipc/pid: service:x share namespaces, not mounts, so they do not
// keep a volume in use and are intentionally excluded here.
func (r *reconciler) servicesUsingVolume(volumeKey string) []string {
	return volumeConsumers(r.project.Services, volumeKey)
}

// volumeConsumers is servicesUsingVolume over an arbitrary set of services.
func volumeConsumers(services types.Services, volumeKey string) []string {
	inSet := map[string]bool{}
	// Seed with services that mount the volume directly.
	for _, key := range slices.Sorted(maps.Keys(services)) {
		service := services[key]
		for _, v := range service.Volumes {
			if v.Source == volumeKey {
				inSet[service.Name] = true
				break
			}
		}
	}
	// Grow the set by transitive volumes_from closure until it stabilizes: a
	// service inherits the mount when it draws volumes from a service already in
	// the set (references to external containers carry no compose dependency).
	for {
		added := false
		for _, key := range slices.Sorted(maps.Keys(services)) {
			service := services[key]
			if inSet[service.Name] {
				continue
			}
			for _, vf := range service.VolumesFrom {
				if strings.HasPrefix(vf, types.ContainerPrefix) {
					continue
				}
				name, _, _ := strings.Cut(vf, ":")
				if inSet[name] {
					inSet[service.Name] = true
					added = true
					break
				}
			}
		}
		if !added {
			break
		}
	}
	return slices.Sorted(maps.Keys(inSet))
}

// containersForServices returns all observed containers belonging to the given
// service names.
func (r *reconciler) containersForServices(services []string) []observedContainer {
	var result []observedContainer
	for _, serviceName := range services {
		result = append(result, r.observed.Containers[serviceName]...)
	}
	return result
}

// reconcileContainers processes each service in dependency order, comparing
// the desired scale and configuration with observed containers.
func (r *reconciler) reconcileContainers() error {
	graph, err := r.serviceGraph()
	if err != nil {
		return err
	}

	// Visit in dependency order (leaves first = services with no deps)
	return r.visitInDependencyOrder(graph, r.reconcileService)
}

// serviceGraph memoizes NewGraph(r.project, ServiceStopped):
// reconcileContainers and planStartPhase both need it within one
// reconcile() call.
func (r *reconciler) serviceGraph() (*depgraph.Graph, error) {
	if r.dependencyGraph == nil {
		graph, err := depgraph.NewGraph(r.project, depgraph.ServiceStopped)
		if err != nil {
			return nil, err
		}
		r.dependencyGraph = graph
	}
	return r.dependencyGraph, nil
}

// visitInDependencyOrder processes services from leaves to roots so that
// dependencies are reconciled before the services that depend on them.
func (r *reconciler) visitInDependencyOrder(g *depgraph.Graph, visit func(types.ServiceConfig) error) error {
	return r.visitVertices(g, vertexChildren, vertexParents, visit)
}

// visitInReverseDependencyOrder processes services from roots to leaves: the
// services that depend on a service are visited before it.
func (r *reconciler) visitInReverseDependencyOrder(g *depgraph.Graph, visit func(types.ServiceConfig) error) error {
	return r.visitVertices(g, vertexParents, vertexChildren, visit)
}

func vertexChildren(v *depgraph.Vertex) map[string]*depgraph.Vertex { return v.Children }
func vertexParents(v *depgraph.Vertex) map[string]*depgraph.Vertex  { return v.Parents }

// visitVertices visits every vertex, once all the vertices precedes returns for
// it have been visited. follows is the inverse of precedes (depgraph keeps
// Children and Parents mirrored). Among the vertices ready to be visited, the
// one with the smallest key goes first, for a deterministic plan output in
// tests. If a cycle leaves no vertex ready, the remaining ones are skipped.
func (r *reconciler) visitVertices(g *depgraph.Graph, precedes, follows func(*depgraph.Vertex) map[string]*depgraph.Vertex, visit func(types.ServiceConfig) error) error {
	// number of predecessors not visited yet, per vertex
	pending := make(map[string]int, len(g.Vertices))
	ready := make(readyQueue, 0, len(g.Vertices))
	for k, v := range g.Vertices {
		pending[k] = len(precedes(v))
		if pending[k] == 0 {
			ready = append(ready, k)
		}
	}
	heap.Init(&ready)

	for len(ready) > 0 {
		next := g.Vertices[ready.pop()]
		for _, successor := range follows(next) {
			pending[successor.Key]--
			if pending[successor.Key] == 0 {
				ready.push(successor.Key)
			}
		}

		service, err := r.project.GetService(next.Service)
		if err != nil {
			return err
		}
		if err := visit(service); err != nil {
			return err
		}
	}
	return nil
}

// readyQueue is a min-heap of vertex keys.
type readyQueue []string

func (q readyQueue) Len() int           { return len(q) }
func (q readyQueue) Less(i, j int) bool { return q[i] < q[j] }
func (q readyQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *readyQueue) Push(x any)        { *q = append(*q, x.(string)) }
func (q *readyQueue) Pop() any {
	old := *q
	last := old[len(old)-1]
	*q = old[:len(old)-1]
	return last
}

// push and pop are heap.Push and heap.Pop without boxing every key in an
// interface value.
func (q *readyQueue) push(key string) {
	*q = append(*q, key)
	heap.Fix(q, len(*q)-1)
}

func (q *readyQueue) pop() string {
	top := (*q)[0]
	last := len(*q) - 1
	(*q)[0] = (*q)[last]
	*q = (*q)[:last]
	if last > 0 {
		heap.Fix(q, 0)
	}
	return top
}

// reconcileService handles a single service: scale down, recreate diverged,
// start stopped, scale up.
func (r *reconciler) reconcileService(service types.ServiceConfig) error {
	if service.Provider != nil && r.options.SkipProviders {
		return nil
	}
	if service.Provider != nil {
		// A provider's relay is a singleton network stand-in, never itself a
		// replica: this branch always plans exactly one OpRunProvider node,
		// regardless of service.GetScale(). scale/deploy.replicas is NOT
		// rejected or otherwise special-cased here -- it is deliberately
		// passed through unmodified as part of the service config the
		// provider receives over its control channel (GetServiceConfigType
		// in plugins.go marshals the whole resolved ServiceConfig, Scale
		// included), so interpreting it -- scaling the real
		// resource the provider manages, ignoring it, or rejecting it itself
		// -- is entirely the provider's call, never Compose's.
		serviceCopy := service
		deps := r.infrastructureDeps(service)
		// A service migrated from replicas to a provider leaves its old
		// containers behind: not converged (a provider service has no
		// replicas to converge) and not orphaned (the service is still in
		// the model). They must go before the provider's relay stands in:
		// the relay takes over the service's canonical container name and
		// its network alias, so a leftover replica is both a name conflict
		// at relay creation and a competing DNS entry serving stale
		// traffic. The relay itself (RelayLabel) is the provider service's
		// legitimate container and is left alone — converged by
		// ensureServiceRelay, not by the plan.
		for i := range r.observed.Containers[service.Name] {
			oc := &r.observed.Containers[service.Name][i]
			if isRelayContainer(oc.Summary) {
				continue
			}
			resID := serviceReplicaID(service.Name, oc.Number)
			stopNode := r.planStop(planning.Operation{
				Type:       planning.OpStopContainer,
				ResourceID: resID,
				Cause:      "service is now provider-backed",
				Container:  &oc.Summary,
				Timeout:    r.options.Timeout,
			})
			removeNode := r.plan.AddNode(planning.Operation{
				Type:       planning.OpRemoveContainer,
				ResourceID: resID,
				Cause:      "service is now provider-backed",
				Container:  &oc.Summary,
			}, "", stopNode)
			r.removedByPlan[resID] = true
			// the provider run deploys the relay: the canonical name must
			// be free by then
			deps = append(deps, removeNode)
		}
		node := r.plan.AddNode(planning.Operation{
			Type:       planning.OpRunProvider,
			ResourceID: "provider:" + service.Name,
			Cause:      "provider service",
			Service:    &serviceCopy,
		}, "", deps...)
		r.serviceNodes[service.Name] = node
		return nil
	}

	expected, err := getScale(service)
	if err != nil {
		return err
	}

	containers := r.observed.Containers[service.Name]
	actual := len(containers)

	strategy := r.options.RecreateDependencies
	if slices.Contains(r.options.Services, service.Name) || len(r.options.Services) == 0 {
		strategy = r.options.Recreate
	}

	// Precompute once per service: mustRecreate is called twice per container
	// (sortContainers + main loop) and the hash/cascade inputs depend on the
	// service, not the container.
	expectedHash, err := serviceHashWithResolvedRefs(service, r.observedContainersByService)
	if err != nil {
		return err
	}
	parentRecreated := r.parentNamespaceRecreated(service)

	// Order containers so that the scale-down below (i >= expected) trims
	// obsolete containers and the highest replica numbers first — see
	// sortContainers for the resulting ordering.
	r.sortContainers(containers, service, expectedHash, parentRecreated, strategy)

	// Collect dependency nodes that container creation should depend on
	infraDeps := r.infrastructureDeps(service)

	var lastNode *planning.PlanNode
	// containerNodes collects every node planned for this service's replicas,
	// so the pre_start hook-runner creation below can wait for the executor's
	// live container view to be final before resolving its target replica.
	var containerNodes []*planning.PlanNode
	// keptRunning reports whether a running replica survives the plan
	// untouched — the start phase will then skip pre_start, so no hook
	// runner is needed.
	keptRunning := false
	// removedByID maps the containers the scale-down below removes to their
	// remove node; upToDate lists the containers kept as they are.
	removedByID := map[string]*planning.PlanNode{}
	var upToDate []*observedContainer

	// Process existing containers
	for i, oc := range containers {
		if i >= expected {
			// Scale down: stop + remove excess containers. Track the remove
			// node so dependent services wait for the scale-down to finish
			// even when no other operation runs on this service.
			resID := serviceReplicaID(service.Name, oc.Number)
			stopNode := r.planStop(planning.Operation{
				Type:       planning.OpStopContainer,
				ResourceID: resID,
				Cause:      "scale down",
				Container:  &containers[i].Summary,
				Timeout:    r.options.Timeout,
			})
			lastNode = r.plan.AddNode(planning.Operation{
				Type:       planning.OpRemoveContainer,
				ResourceID: resID,
				Cause:      "scale down",
				Container:  &containers[i].Summary,
			}, "", stopNode)
			r.removedByPlan[resID] = true
			removedByID[oc.ID] = lastNode
			containerNodes = append(containerNodes, lastNode)
			continue
		}

		if r.mustRecreate(service, expectedHash, parentRecreated, oc, strategy) {
			lastNode = r.planRecreateContainer(service, &containers[i], infraDeps)
			r.setContainerNode(service.Name, oc.Number, lastNode)
			containerNodes = append(containerNodes, lastNode)
			r.recreatedServices[service.Name] = true
			continue
		}

		// Container is up-to-date
		upToDate = append(upToDate, &containers[i])
		switch oc.State {
		case container.StateRunning, container.StateCreated, container.StateRestarting, container.StateExited:
			// Nothing to plan. Starting created/exited containers is NOT the
			// plan's job: `up` runs a separate start phase afterwards
			// (start.go), which lists containers again and starts them in
			// dependency order. Exited containers are deliberately left as-is
			// here so that phase (or the user) decides.
			if oc.State == container.StateRunning {
				// Observed state is a snapshot from before this plan ran: a
				// container reported running here may already be scheduled
				// to stop elsewhere in the plan (a network recreate, a
				// restart: true dependency cascade, ...) via stoppedByPlan.
				// It will not be running by the time the start phase
				// evaluates pre_start, so it does not count as kept.
				if _, alreadyStopped := r.stoppedByPlan[oc.ID]; !alreadyStopped {
					keptRunning = true
				}
			}
		default:
			// Any other state (paused, dead, ...): attempt to (re)start
			lastNode = r.plan.AddNode(planning.Operation{
				Type:       planning.OpStartContainer,
				ResourceID: serviceReplicaID(service.Name, oc.Number),
				Cause:      "not running",
				Container:  &containers[i].Summary,
			}, "", infraDeps...)
			r.setContainerNode(service.Name, oc.Number, lastNode)
			containerNodes = append(containerNodes, lastNode)
			// The replica is running once this op executes, so the start
			// phase will skip pre_start for the service.
			keptRunning = true
		}
	}

	r.planRestoreNames(service, containers, upToDate, removedByID)

	// Scale up: create new containers
	nextNum := nextContainerNumber(r.observedSummaries(service.Name))
	for i := 0; i < expected-actual; i++ {
		number := nextNum + i
		name := naming.ContainerName(r.project.Name, service, number)
		serviceCopy := service // copy for pointer stability
		lastNode = r.plan.AddNode(planning.Operation{
			Type:       planning.OpCreateContainer,
			ResourceID: serviceReplicaID(service.Name, number),
			Cause:      "no existing container",
			Service:    &serviceCopy,
			Number:     number,
			Name:       name,
		}, "", infraDeps...)
		r.setContainerNode(service.Name, number, lastNode)
		containerNodes = append(containerNodes, lastNode)
	}

	r.planPreStartHookRunners(service, expected, keptRunning, containerNodes, infraDeps)

	if lastNode != nil {
		r.serviceNodes[service.Name] = lastNode
	}
	return nil
}

// planPreStartHookRunners plans the create-phase side of the pre_start hook
// lifecycle. With no running replica surviving the plan, it purges every
// observed hook-runner container (leftovers of a previous run that failed, or
// was never started) and — when there is also a replica to start (scale > 0)
// — creates one fresh runner per declared hook. The purge requires neither
// hooks to still be declared nor a positive scale: a service that dropped its
// pre_start declarations or was scaled down to zero must not keep runners of
// the prior generation accumulating until down — the same rationale as the
// per_replica return below. The start phase only executes runners prepared
// here; it never creates one itself.
//
// Purges are best-effort (a failed removal only warns) but the creates depend
// on them: runner names are deterministic, so a genuinely stuck old runner
// surfaces as a name conflict on the create.
// The creates also depend on every replica node and on the infrastructure, so
// the executor resolves the target replica (VolumesFrom) against a final live
// view with networks in place. When a running replica survives the plan, the
// start phase skips pre_start entirely: nothing is created, and a hook
// container retained after a failure stays available for inspection.
func (r *reconciler) planPreStartHookRunners(service types.ServiceConfig, expectedScale int, keptRunning bool, containerNodes, infraDeps []*planning.PlanNode) {
	if keptRunning {
		return
	}
	serviceCopy := service
	deps := slices.Concat(containerNodes, infraDeps)
	stale := slices.Clone(r.observed.HookContainers[service.Name])
	slices.SortFunc(stale, func(a, b observedContainer) int { return strings.Compare(a.ID, b.ID) })
	for i := range stale {
		node := r.plan.AddNode(planning.Operation{
			Type:          planning.OpRemoveContainer,
			ResourceID:    fmt.Sprintf("hook:%s:stale:%s", service.Name, stale[i].ID[:min(12, len(stale[i].ID))]),
			Cause:         "stale pre_start hook container",
			Service:       &serviceCopy,
			Container:     &stale[i].Summary,
			RemoveVolumes: true,
			BestEffort:    true,
		}, "")
		deps = append(deps, node)
	}
	if expectedScale == 0 {
		// No replica will start, so there is no hook to prepare — but the
		// stale-runner purge above already ran: scaling a service down to
		// zero must not leave runners of the prior generation behind.
		return
	}
	if perReplicaHookIndex(service) >= 0 {
		// per_replica is not yet supported (docker/compose#14259):
		// runPreStart validates every hook up front and rejects the whole
		// service before executing any of them. Planning creates here would
		// only orphan runners that can never run — nothing to prepare until
		// the hook declares per_replica: false. The stale-runner purge
		// above still runs unconditionally: a user switching a hook to
		// per_replica: true must not be left with runners from a prior,
		// non-per_replica generation accumulating forever.
		return
	}
	for i := range service.PreStart {
		node := r.plan.AddNode(planning.Operation{
			Type:       planning.OpCreateHookContainer,
			ResourceID: fmt.Sprintf("hook:%s:%s:%d", service.Name, preStartHookType, i),
			Cause:      "pre_start hook",
			Service:    &serviceCopy,
			HookIndex:  i,
			Name:       getHookContainerName(r.project.Name, service.Name, i),
		}, "", deps...)
		r.hookRunnerNodes[service.Name] = append(r.hookRunnerNodes[service.Name], node)
	}
}

// mustRecreate decides whether oc must be recreated to match expected. The
// expectedHash and parentRecreated inputs are precomputed once per service by
// reconcileService — see expectedConfigHash and parentNamespaceRecreated for
// the rationale (issue #13878).
func (r *reconciler) mustRecreate(expected types.ServiceConfig, expectedHash string, parentRecreated bool, oc observedContainer, policy string) bool {
	switch policy {
	case api.RecreateNever:
		return false
	case api.RecreateForce:
		return true
	}
	if parentRecreated {
		return true
	}
	if oc.ConfigHash != expectedHash {
		return true
	}
	if oc.ImageDigest != expected.CustomLabels[api.ImageDigestLabel] {
		return true
	}
	if oc.ImageVolumeDigest != expected.CustomLabels[api.ImageVolumeDigestLabel] {
		return true
	}
	if r.hasNetworkMismatch(expected, oc) {
		return true
	}
	return r.hasVolumeMismatch(expected, oc)
}

// parentNamespaceRecreated reports whether any namespace- or volume-sharing
// parent of service has at least one container scheduled for recreation. The
// parent set is derived from service itself (network_mode/ipc/pid and volumes_from)
// rather than depends_on, so the cascade fires only when a stale
// "container:<id>" reference would otherwise be left behind.
func (r *reconciler) parentNamespaceRecreated(service types.ServiceConfig) bool {
	for _, mode := range []string{service.NetworkMode, service.Ipc, service.Pid} {
		if name := getDependentServiceFromMode(mode); name != "" && r.recreatedServices[name] {
			return true
		}
	}
	for _, vol := range service.VolumesFrom {
		if strings.HasPrefix(vol, types.ContainerPrefix) {
			continue
		}
		name, _, _ := strings.Cut(vol, ":")
		if r.recreatedServices[name] {
			return true
		}
	}
	return false
}

// serviceHashWithResolvedRefs mirrors what the executor persists at create
// time: service references (network_mode/ipc/pid: service:X, volumes_from) are
// resolved against the observed containers snapshot before hashing. On
// resolution failure (e.g. referenced parent absent) the raw form is hashed —
// it cannot match the persisted hash either way, so recreation is forced.
//
// Only fields mutated by resolveServiceReferences need defensive copying.
// service.Networks (a map) is left shared because resolveServiceReferences does
// not touch it; revisit if that changes.
func serviceHashWithResolvedRefs(service types.ServiceConfig, containers map[string]Containers) (string, error) {
	resolved := service
	resolved.VolumesFrom = slices.Clone(service.VolumesFrom)
	_ = resolveServiceReferences(&resolved, containers)
	return confighash.ServiceHash(resolved)
}

// hasNetworkMismatch checks if the container is not connected to all expected
// networks, whatever its state: a stopped container still refers to the
// networks it was attached to, and starting it once one was removed and created
// again fails ("network <id> not found").
//
// When the network exists, the container must be connected to it by ID. When it
// does not, because it was removed and is about to be created, a container that
// is attached to a network of that name refers to the removed one. A container
// that was created but never started has no network ID yet: its connection to
// the network of that name can't be told apart from the expected one, and is
// not a mismatch.
func (r *reconciler) hasNetworkMismatch(expected types.ServiceConfig, oc observedContainer) bool {
	for _, net := range slices.Sorted(maps.Keys(expected.Networks)) {
		obs, exists := r.resolvedNetworks[net]
		if !exists {
			desired, ok := r.project.Networks[net]
			if ok && !bool(desired.External) && oc.ConnectedNetworks[desired.Name] != "" {
				return true
			}
			continue
		}
		if obs.ID == "" || obs.ID == "swarm" {
			continue
		}
		found := false
		for name, netID := range oc.ConnectedNetworks {
			if netID == obs.ID || (netID == "" && name == obs.Name) {
				found = true
				break
			}
		}
		if !found {
			return true
		}
	}
	return false
}

// hasVolumeMismatch checks if the container is missing any expected volume mounts.
func (r *reconciler) hasVolumeMismatch(expected types.ServiceConfig, oc observedContainer) bool {
	for _, vol := range expected.Volumes {
		if vol.Type != string(mmount.TypeVolume) || vol.Source == "" {
			continue
		}
		expectedName := ""
		if obs, ok := r.resolvedVolumes[vol.Source]; ok {
			expectedName = obs.Name
		}
		if expectedName == "" {
			continue
		}
		found := false
		for _, m := range oc.Summary.Mounts {
			if m.Type == mmount.TypeVolume && m.Name == expectedName {
				found = true
				break
			}
		}
		if !found {
			return true
		}
	}
	return false
}

// planStartPhase appends the Start phase to the plan: for every service, a
// replica chain of start-phase operations — dependency conditions first, one
// optional OpRunPreStart when no replica was running at observation, then per
// replica inject+start (OpStartContainer, enriched by the executor) and
// post_start hooks, each replica chained after the previous one to keep
// the sequential start order, visible in the plan.
//
// Conditions other than service_started materialize as OpWaitCondition
// nodes, deduplicated per (service, condition) across dependents; health is
// deliberately re-observed at execution time — the plan only encodes what to
// wait for, never a stale observation. service_started needs no node: a
// plain DAG edge to the dependency's chain end expresses it.
func (r *reconciler) planStartPhase() error {
	graph, err := r.serviceGraph()
	if err != nil {
		return err
	}
	return r.visitInDependencyOrder(graph, r.planServiceStart)
}

// startReplica is a container the start phase must bring to running: either
// materialized by a create-phase node (create) or already observed (container).
type startReplica struct {
	resID  string
	number int // replica number, the start order within the service
	// container is the observed container to start; nil when the create
	// phase materializes it.
	container *container.Summary
	// after is the create-phase node this replica's start must follow, when
	// the create phase planned one.
	after *planning.PlanNode
	// createNodeID is the ID of the node whose execution result carries the
	// materialized container (the OpCreateContainer node); 0 when the
	// container is observed.
	createNodeID int
}

// isReplicaRelay reports whether rep's observed container is a provider
// relay -- only possible when it's an OBSERVED container (nil when the
// create phase just materialized it, which can never produce a relay for a
// service declared without provider: at plan time). Reachable when a
// service's provider: declaration was removed without an intervening
// `up`/create to converge the daemon: under pure ScopeStart its old relay is
// still there, observed like any other container. A relay is a shell-less
// scratch binary -- enriching its start with secret/config injection or
// running hooks against it would at best no-op, at worst fail outright
// (Copilot review finding on #14296).
func isReplicaRelay(rep startReplica) bool {
	return rep.container != nil && isRelayContainer(*rep.container)
}

// plannedReplica builds the startReplica for a container the create phase
// already planned a node for. The node registered in containerNodes is not
// always the one whose execution result carries the container ID: a recreate
// chain registers its final rename node, whose CreateNodeID names the actual
// create node.
func plannedReplica(service string, number int, node *planning.PlanNode) startReplica {
	rep := startReplica{resID: serviceReplicaID(service, number), number: number, after: node}
	switch node.Operation.Type {
	case planning.OpCreateContainer:
		rep.createNodeID = node.ID
	case planning.OpRenameContainer:
		rep.createNodeID = node.Operation.CreateNodeID
	default:
		// no other node type is registered in containerNodes today
		// (exceptional-state restarts are filtered out before this point);
		// leave the target unresolved so execution fails with a clean "no
		// materialized container" error instead of panicking here
	}
	return rep
}

// serviceReplicaID is the canonical resource ID of one service replica:
// every producer of the "service:<name>:<number>" form goes through it so
// the format lives in exactly one place (nothing parses it back — plan
// bookkeeping is keyed by service and number, not by resource ID).
func serviceReplicaID(service string, number int) string {
	return fmt.Sprintf("service:%s:%d", service, number)
}

// startGroupID is the event-group key of one replica's start chain.
func startGroupID(resID string) string {
	return "start:" + strings.TrimPrefix(resID, "service:")
}

// setContainerNode records the create-phase node materializing a replica.
func (r *reconciler) setContainerNode(service string, number int, node *planning.PlanNode) {
	if r.containerNodes[service] == nil {
		r.containerNodes[service] = map[int]*planning.PlanNode{}
	}
	r.containerNodes[service][number] = node
}

// exceptionalStateRestartNodes returns every create-phase bare-restart node
// (OpStartContainer) planned for this service's exceptional-state (paused,
// dead) replicas, in deterministic replica-number order. serviceNodes keeps
// only the LAST node processed for a service's create-phase convergence --
// correct for a single replica, but a scaled service with more than one
// exceptional-state replica needs every one of them in startChainEnds, or a
// service_started consumer could run while another replica's restart is
// still pending.
func (r *reconciler) exceptionalStateRestartNodes(service string) []*planning.PlanNode {
	planned := r.containerNodes[service]
	numbers := make([]int, 0, len(planned))
	for number, node := range planned {
		if node.Operation.Type == planning.OpStartContainer {
			numbers = append(numbers, number)
		}
	}
	sort.Ints(numbers)
	nodes := make([]*planning.PlanNode, len(numbers))
	for i, number := range numbers {
		nodes[i] = planned[number]
	}
	return nodes
}

// startPhaseReplicas collects the replicas to start, ascending number:
// containers materialized by the create phase plus observed up-to-date
// containers not running — exactly the set a start acts on. anyRunning
// reports whether a replica will be running when
// the start phase looks: running at observation and left untouched by the
// plan, or brought to running by the create phase itself (the bare restart
// of exceptional states). Both gate pre_start and take no start node — a
// running container is neither re-started nor injected into.
func (r *reconciler) startPhaseReplicas(service types.ServiceConfig) (replicas []startReplica, anyRunning bool) {
	planned := r.containerNodes[service.Name]
	seen := map[int]bool{}
	for i := range r.observed.Containers[service.Name] {
		oc := &r.observed.Containers[service.Name][i]
		resID := serviceReplicaID(service.Name, oc.Number)
		if r.removedByPlan[resID] {
			// condemned by the create phase (scale-down): gone by the time
			// the start phase would look, so it neither starts
			// nor counts as running for the pre_start gating
			seen[oc.Number] = true
			continue
		}
		if node, ok := planned[oc.Number]; ok {
			seen[oc.Number] = true
			if node.Operation.Type == planning.OpStartContainer {
				// exceptional-state restart (paused, dead, ...): the
				// create-phase bare start already brings it to running
				anyRunning = true
				continue
			}
			replicas = append(replicas, plannedReplica(service.Name, oc.Number, node))
			continue
		}
		if oc.State == container.StateRunning {
			if stopNode, stopped := r.stoppedByPlan[oc.ID]; stopped {
				// the create phase stops this container WITHOUT recreating
				// it (network recreate): it will be down when the start
				// phase looks, so the plan restarts it, ordered after the
				// container's last reconnect (else its stop). Not running
				// for the pre_start gating.
				after := stopNode
				if reconnects := r.connectNodes[oc.ID]; len(reconnects) > 0 {
					after = reconnects[len(reconnects)-1]
				}
				seen[oc.Number] = true
				replicas = append(replicas, startReplica{resID: resID, number: oc.Number, container: &oc.Summary, after: after})
				continue
			}
			anyRunning = true
			continue
		}
		seen[oc.Number] = true
		replicas = append(replicas, startReplica{resID: resID, number: oc.Number, container: &oc.Summary})
	}
	for number, node := range planned {
		if !seen[number] {
			replicas = append(replicas, plannedReplica(service.Name, number, node))
		}
	}
	// the map iteration above is unordered: this sort CARRIES the plan's
	// determinism, on top of expressing the numeric start order
	slices.SortFunc(replicas, func(a, b startReplica) int { return cmp.Compare(a.number, b.number) })
	return replicas, anyRunning
}

// startPhaseDependencies turns the service's depends_on into plan
// prerequisites: a service_started condition is a plain edge to the
// dependency's chain end, any other condition a deduplicated OpWaitCondition
// node re-evaluated at execution time. Which dependencies need a wait node
// is delegated to shouldWaitForDependency — the gate waitDependencies shares
// — errors included: a dependency that is neither declared nor disabled is a
// hard failure.
func (r *reconciler) startPhaseDependencies(service types.ServiceConfig) ([]*planning.PlanNode, error) {
	var depNodes []*planning.PlanNode
	for _, dep := range slices.Sorted(maps.Keys(service.DependsOn)) {
		cfg := service.DependsOn[dep]
		targets := r.startChainEnds[dep]
		if len(targets) == 0 {
			if node, ok := r.serviceNodes[dep]; ok {
				targets = []*planning.PlanNode{node}
			}
		}
		shouldWait, err := shouldWaitForDependency(dep, cfg, r.project)
		if err != nil {
			return nil, err
		}
		if !shouldWait {
			depNodes = append(depNodes, targets...)
			continue
		}
		depNodes = append(depNodes, r.waitConditionNode(dep, cfg, targets))
	}
	return depNodes, nil
}

// waitConditionNode returns the shared wait node for (dep, condition),
// creating it on first use. required:false marks it best-effort — a missing
// dependency is skipped, not fatal; one required dependent upgrades the
// shared node for everyone.
func (r *reconciler) waitConditionNode(dep string, cfg types.ServiceDependency, targets []*planning.PlanNode) *planning.PlanNode {
	key := dep + ":" + cfg.Condition
	wait, ok := r.waitNodes[key]
	if !ok {
		wait = r.plan.AddNode(planning.Operation{
			Type:       planning.OpWaitCondition,
			ResourceID: fmt.Sprintf("wait:%s:%s", dep, cfg.Condition),
			Cause:      "depends_on condition",
			Name:       dep,
			Condition:  cfg.Condition,
			BestEffort: !cfg.Required,
		}, "", targets...)
		wait.Phase = planning.PhaseStart
		r.waitNodes[key] = wait
		return wait
	}
	if cfg.Required && wait.Operation.BestEffort {
		wait.Operation.BestEffort = false
	}
	// merge this caller's prerequisites into the shared node. Today every
	// caller passes the same targets (startChainEnds[dep] is fixed before
	// any dependent is visited), so this is defensive — but relying on that
	// silently would break the day the targets diverge per caller.
	for _, target := range targets {
		if !slices.Contains(wait.DependsOn, target) {
			wait.DependsOn = append(wait.DependsOn, target)
		}
	}
	return wait
}

// planProviderStart is the start-phase visit of a provider service: no
// container to start, but its own depends_on still applies, as for every
// service, providers included. Its chain end is its create-phase
// RunProvider node (the deployment itself), plus
// those dependency prerequisites when it has any -- a consumer must wait for
// both: the provider's own dependencies satisfied AND the provider actually
// deployed, not either in isolation. Before this ordering was corrected, a
// provider with both an upstream dependency and a downstream consumer let
// the dependency wait substitute for the deploy node entirely, so the
// consumer could start while the provider's plugin/relay deployment was
// still running.
//
// Under pure ScopeStart (`compose start`), serviceNodes[service.Name] is
// never set at all: OpRunProvider is emitted by the create phase
// (reconcileService), which plan-based start-only callers never run. Without
// planProviderRelayRestart below, a stopped relay container had no start
// node planned for it anywhere, so `compose start` on a provider-backed
// service returned success without actually starting its relay -- found by
// the e2e suite (TestProviderPublishEndpoint) once ScopeStart became a real,
// exercised path.
func (r *reconciler) planProviderStart(service types.ServiceConfig) error {
	depNodes, err := r.startPhaseDependencies(service)
	if err != nil {
		return err
	}
	ends := depNodes
	if node, ok := r.serviceNodes[service.Name]; ok && !slices.Contains(ends, node) {
		ends = append(ends, node)
	} else if !r.options.SkipProviders {
		// serviceNodes[service.Name] is also absent when reconcileService
		// itself skipped this provider (r.options.SkipProviders, e.g. watch's
		// rebuild): that is an explicit request to leave it alone, not the
		// create phase never having run, so it must not fall through to
		// planProviderRelayRestart.
		if restart := r.planProviderRelayRestart(service, depNodes); restart != nil {
			ends = append(ends, restart)
		}
	}
	if len(ends) > 0 {
		r.startChainEnds[service.Name] = ends
	}
	return nil
}

// planProviderRelayRestart plans the start of the provider's own observed,
// not-running containers when the create phase didn't already converge them
// (see planProviderStart's caller). Bare-vs-enriched is decided
// PER CONTAINER (isRelayContainer), never from the service's
// currently declared type: a provider: declaration can change without an
// intervening `up`/create, so under pure ScopeStart the observed container
// can be the real relay (bare start) or a stale non-relay replica left over
// from before the service became provider-backed (enriched start, hooks
// included). That is exactly what the ordinary replica chain does, so it is
// shared with planServiceStart (chainStartReplicas).
//
// deps is the provider's own startPhaseDependencies: under pure ScopeStart
// there is no Create->Start barrier separating this provider from its
// siblings, so without its own depends_on wired in here this node could start
// before a required dependency's condition wait resolves.
func (r *reconciler) planProviderRelayRestart(service types.ServiceConfig, deps []*planning.PlanNode) *planning.PlanNode {
	replicas, anyRunning := r.startPhaseReplicas(service)
	return r.chainStartReplicas(service, replicas, anyRunning, deps)
}

// observedAnyContainer reports whether the project owns at least one container
// on the daemon, orphans included.
func (r *reconciler) observedAnyContainer() bool {
	if len(r.observed.Orphans) > 0 {
		return true
	}
	for _, ctrs := range r.observed.Containers {
		if len(ctrs) > 0 {
			return true
		}
	}
	return false
}

func (r *reconciler) planServiceStart(service types.ServiceConfig) error {
	if service.Provider != nil {
		return r.planProviderStart(service)
	}
	// deploy.replicas: 0 is an unconditional no-op, but a service with
	// scale: 0 is still visited -- its depends_on
	// conditions are evaluated and its dependents ordered after them -- and
	// whatever replicas it already owns are started (scope Start only: the
	// create phase removes them all under CreateStart). It is just never an
	// error for it to have no container to start.
	if service.Deploy != nil && service.Deploy.Replicas != nil && *service.Deploy.Replicas == 0 {
		return nil
	}

	replicas, anyRunning := r.startPhaseReplicas(service)
	// dependency conditions are evaluated even when nothing has to start:
	// every visited service evaluates its dependencies (the plan's wait
	// nodes) BEFORE looking at what to start, so an up with everything
	// running still fails on an unhealthy required dependency — and a dependency
	// error wins over "no container to start", in that same order
	depNodes, err := r.startPhaseDependencies(service)
	if err != nil {
		return err
	}
	if len(replicas) == 0 && !anyRunning && r.options.Scope == ScopeStart && service.GetScale() > 0 && !r.observedAnyContainer() {
		// the "no container to start" check is project-wide -- it looks at
		// the whole project's container list,
		// so a service without a container next to existing ones is a no-op
		// and only a project with no container at all fails. Only reachable
		// under scope Start, since CreateStart would have planned the
		// missing creates
		return errNoContainerToStart(service.Name)
	}
	if len(replicas) == 0 {
		// the visit still happened: dependents order after its prerequisites
		// (waits, service_started edges) AND after every create phase's own
		// exceptional-state restart node (anyRunning via a bare
		// OpStartContainer, same reasoning as planProviderStart) -- not
		// either/or: a consumer must wait for both the dependency and every
		// such restart actually happening, or it can start before a
		// paused/dead replica's container is running again. A scaled
		// service can have more than one exceptional-state replica, so this
		// collects all of them (exceptionalStateRestartNodes), not just the
		// single last node serviceNodes retains.
		ends := depNodes
		for _, node := range r.exceptionalStateRestartNodes(service.Name) {
			if !slices.Contains(ends, node) {
				ends = append(ends, node)
			}
		}
		if len(ends) > 0 {
			r.startChainEnds[service.Name] = ends
		}
		// no entry otherwise (ScopeStart, all running, no depends_on): the
		// visit had no effect, so dependents have nothing to order after —
		// a service_started condition on a running dependency is already
		// satisfied, as when nothing needs starting
		return nil
	}

	r.startChainEnds[service.Name] = []*planning.PlanNode{r.chainStartReplicas(service, replicas, anyRunning, depNodes)}
	return nil
}

// chainStartReplicas plans the start of replicas (ascending number) as one
// sequential chain after prev: the service-wide pre_start hook when it is
// eligible, then per replica inject+start and post_start, replica n+1 waiting
// for the end of replica n's chain. It returns the end of the chain, nil when
// there is no replica to start.
func (r *reconciler) chainStartReplicas(service types.ServiceConfig, replicas []startReplica, anyRunning bool, prev []*planning.PlanNode) *planning.PlanNode {
	if len(replicas) == 0 {
		return nil
	}

	// pre_start runs once per service, only when no replica was running at
	// observation (initial up, force-recreate, or
	// spec change), decided at plan time. Never against a stale relay left
	// over from before the service's provider: declaration was removed
	// (isReplicaRelay) -- it has no shell/process for the hook's VolumesFrom
	// sharing to target.
	preStarted := len(service.PreStart) > 0 && !anyRunning && !isReplicaRelay(replicas[0])
	if preStarted {
		serviceCopy := service
		first := replicas[0]
		op := planning.Operation{
			Type:         planning.OpRunPreStart,
			ResourceID:   first.resID,
			Cause:        "pre_start hooks",
			Service:      &serviceCopy,
			Container:    first.container,
			CreateNodeID: first.createNodeID,
		}
		// clone: appending into prev's backing array would silently mutate
		// depNodes' hidden capacity (they share it)
		deps := slices.Clone(prev)
		if first.after != nil {
			deps = append(deps, first.after)
		}
		// the hooks execute the runners the create phase prepared: they must
		// exist before RunPreStart runs
		deps = append(deps, r.hookRunnerNodes[service.Name]...)
		preStart := r.plan.AddNode(op, startGroupID(first.resID), deps...)
		preStart.Phase = planning.PhaseStart
		prev = []*planning.PlanNode{preStart}
	}

	// the replica chain: inject+start then post_start of replica n+1 waits
	// for the end of replica n's chain — today's sequential start order
	var chainEnd *planning.PlanNode
	for i, rep := range replicas {
		serviceCopy := service
		relay := isReplicaRelay(rep)
		group := startGroupID(rep.resID)
		op := planning.Operation{
			Type:         planning.OpStartContainer,
			ResourceID:   rep.resID,
			Cause:        "start",
			Container:    rep.container,
			CreateNodeID: rep.createNodeID,
		}
		if !relay {
			op.Service = &serviceCopy
		}
		deps := slices.Clone(prev)
		if rep.after != nil && (i > 0 || !preStarted) {
			// the first replica's create node is already carried through the
			// pre_start node when one was planned: no redundant direct edge
			deps = append(deps, rep.after)
		}
		start := r.plan.AddNode(op, group, deps...)
		start.Phase = planning.PhaseStart
		chainEnd = start
		if !relay && len(service.PostStart) > 0 {
			post := r.plan.AddNode(planning.Operation{
				Type:         planning.OpRunPostStart,
				ResourceID:   rep.resID,
				Cause:        "post_start hooks",
				Service:      &serviceCopy,
				Container:    rep.container,
				CreateNodeID: op.CreateNodeID,
			}, group, start)
			post.Phase = planning.PhaseStart
			chainEnd = post
		}
		prev = []*planning.PlanNode{chainEnd}
	}
	return chainEnd
}

// planStop adds the stop of a container to the plan. When the service of the
// container has pre_stop hooks they run first, as a node of their own that the
// stop depends on: whichever operation decides to stop a container (a recreate,
// a scale down, a recreated network or volume...) runs them, as a restart or a
// down does. The node returned is the stop, so whatever depends on it waits for
// the hooks too. (A recreation runs them before it creates the replacement, see
// planRecreateContainer.)
//
// A container is stopped once per plan: when an earlier stage already scheduled
// its stop (a recreated network, a restarted dependent...) that node is returned
// and no second chain of hooks and stop is added, which would run the hooks twice
// and let one stop interrupt the hooks of the other.
//
// deps are the nodes the stop waits for: the hooks wait for them, as they are
// its first step.
func (r *reconciler) planStop(op planning.Operation, deps ...*planning.PlanNode) *planning.PlanNode {
	if op.Container != nil {
		if stop, already := r.stoppedByPlan[op.Container.ID]; already {
			return stop
		}
	}
	var stop *planning.PlanNode
	if hooks := r.planPreStop(op.ResourceID, op.Container, "", deps...); hooks != nil {
		stop = r.plan.AddNode(op, "", hooks)
	} else {
		stop = r.plan.AddNode(op, "", deps...)
	}
	if op.Container != nil {
		r.stoppedByPlan[op.Container.ID] = stop
	}
	return stop
}

// preStopOf returns the node of the pre_stop hooks a stop waits for, nil when it
// waits for none.
func preStopOf(stop *planning.PlanNode) *planning.PlanNode {
	for _, dep := range stop.DependsOn {
		if dep.Operation.Type == planning.OpRunPreStop {
			return dep
		}
	}
	return nil
}

// planStopPhase plans `compose stop`: the containers of the targeted services
// are stopped, in reverse dependency order, as `down` does: a service is
// stopped once the services that depend on it are, whether they are targeted
// or not (a dependent that is not targeted is not stopped, but the order holds
// across it). Nothing else is touched: no network, no volume, no dependent.
func (r *reconciler) planStopPhase() error {
	return r.planTeardown(r.options.Services, false)
}

// planDownPhase plans the teardown of `compose down` for its containers: those
// of the targeted services and of the services depending on them are stopped
// and removed, in reverse dependency order, then the orphans when they are asked
// for, then the pre_start hook containers a failed hook left behind, then the
// networks, then the jobs, the images and the volumes.
func (r *reconciler) planDownPhase() error {
	targets := r.options.Services
	if len(targets) > 0 {
		graph, err := r.serviceGraph()
		if err != nil {
			return err
		}
		targets = graph.WithDependents(targets)
	}
	if err := r.planTeardown(targets, true); err != nil {
		return err
	}
	if r.options.RemoveOrphans {
		r.planDownOrphans()
	}
	r.planDownHookContainers()
	r.planDownNetworks()
	r.planDownJobs()
	r.planDownImages()
	r.planDownVolumes()
	return nil
}

// planTeardown visits the services in reverse dependency order and plans the
// teardown of the targeted ones (all of them when targets is empty): their
// containers are stopped, and removed too when remove is set.
func (r *reconciler) planTeardown(targets []string, remove bool) error {
	graph, err := r.serviceGraph()
	if err != nil {
		return err
	}
	return r.visitInReverseDependencyOrder(graph, func(service types.ServiceConfig) error {
		r.planServiceTeardown(graph, service, targets, remove)
		return nil
	})
}

// planServiceTeardown plans the stop of every container of a service when it is
// targeted: the pre_stop hooks, the stop, the removal for a down, and, for a
// service a provider backs, the stop (the down) of the provider once its
// containers (the relay it may have deployed) are. It always records what the
// services it depends on have to wait for.
func (r *reconciler) planServiceTeardown(graph *depgraph.Graph, service types.ServiceConfig, targets []string, remove bool) {
	var after []*planning.PlanNode
	for _, dependent := range slices.Sorted(maps.Keys(graph.Vertices[service.Name].Parents)) {
		after = append(after, r.stopEnds[dependent]...)
	}
	if len(targets) > 0 && !slices.Contains(targets, service.Name) {
		r.stopEnds[service.Name] = after
		return
	}

	cause := "stop requested"
	if remove {
		cause = "down requested"
	}
	// a provider service may still own a project container, the relay deployed
	// when it published endpoints: it is stopped the same way as any container,
	// the plugin's own stop only concerns the provider's resource
	var ends []*planning.PlanNode
	for i := range r.observed.Containers[service.Name] {
		oc := &r.observed.Containers[service.Name][i]
		resID := serviceReplicaID(service.Name, oc.Number)
		end := r.planStop(planning.Operation{
			Type:       planning.OpStopContainer,
			ResourceID: resID,
			Cause:      cause,
			Container:  &oc.Summary,
			Timeout:    r.options.Timeout,
			IgnoreGone: true,
		}, after...)
		if remove {
			end = r.planRemove(planning.Operation{
				Type:          planning.OpRemoveContainer,
				ResourceID:    resID,
				Cause:         cause,
				Container:     &oc.Summary,
				RemoveVolumes: r.options.RemoveVolumes,
				IgnoreGone:    true,
			}, end)
		}
		ends = append(ends, end)
	}
	if service.Provider != nil {
		serviceCopy := service
		providerOp := planning.OpStopProvider
		if remove {
			providerOp = planning.OpDownProvider
		}
		ends = []*planning.PlanNode{r.plan.AddNode(planning.Operation{
			Type:       providerOp,
			ResourceID: "provider:" + service.Name,
			Cause:      cause,
			Service:    &serviceCopy,
		}, "", append(ends, after...)...)}
	}
	if len(ends) == 0 {
		ends = after
	} else {
		r.teardownEnds = append(r.teardownEnds, ends...)
	}
	r.stopEnds[service.Name] = ends
}

// planRemove adds the removal of a container to the plan, once it is stopped. A
// container is removed once per plan: the node of an earlier removal is returned
// when there is one.
func (r *reconciler) planRemove(op planning.Operation, stop *planning.PlanNode) *planning.PlanNode {
	if removal, already := r.removedContainers[op.Container.ID]; already {
		return removal
	}
	removal := r.plan.AddNode(op, "", stop)
	r.removedContainers[op.Container.ID] = removal
	return removal
}

// planDownOrphans plans the removal of the orphans, once the services are torn
// down. The one-offs of a service that is torn down are not orphans a second
// time, whereas those of a service that is left alone are. An orphan has no
// service in the model, so no hook to run, and no volume of its own is removed.
func (r *reconciler) planDownOrphans() {
	for i := range r.observed.Orphans {
		oc := &r.observed.Orphans[i]
		if _, already := r.removedContainers[oc.ID]; already {
			continue
		}
		resID := "orphan:" + oc.Name
		stop := r.planStop(planning.Operation{
			Type:       planning.OpStopContainer,
			ResourceID: resID,
			Cause:      "orphaned container",
			Container:  &oc.Summary,
			Timeout:    r.options.Timeout,
			IgnoreGone: true,
		}, r.teardownEnds...)
		r.planRemove(planning.Operation{
			Type:       planning.OpRemoveContainer,
			ResourceID: resID,
			Cause:      "orphaned container",
			Container:  &oc.Summary,
			IgnoreGone: true,
		}, stop)
	}
}

// containersGone returns the nodes after which every container the teardown
// removes is gone: the removals, and the end of the services that have none
// to make (a provider service, whose plugin is part of the teardown).
func (r *reconciler) containersGone() []*planning.PlanNode {
	gone := slices.Clone(r.teardownEnds)
	for _, removal := range r.removedContainers {
		if !slices.Contains(gone, removal) {
			gone = append(gone, removal)
		}
	}
	slices.SortFunc(gone, func(a, b *planning.PlanNode) int { return cmp.Compare(a.ID, b.ID) })
	return gone
}

// planDownHookContainers plans the removal of the pre_start hook containers a
// failed hook run left behind, once every other container is gone: the runner
// shares the volumes and the networks of its service. They are not replicas
// nor orphans, and carry no config hash, hence their own observed set. A
// removal that fails only warns, the same as the purge of a stale runner by a
// plan that creates them: a runner that stays does not stop the teardown.
func (r *reconciler) planDownHookContainers() {
	gone := r.containersGone()
	for _, service := range slices.Sorted(maps.Keys(r.observed.HookContainers)) {
		for i := range r.observed.HookContainers[service] {
			hook := &r.observed.HookContainers[service][i]
			r.removedContainers[hook.ID] = r.plan.AddNode(planning.Operation{
				Type:          planning.OpRemoveContainer,
				ResourceID:    "hook:" + hook.Name,
				Cause:         "retained pre_start hook container",
				Container:     &hook.Summary,
				RemoveVolumes: true,
				BestEffort:    true,
			}, "", gone...)
		}
	}
}

// planDownNetworks plans the removal of the networks of the project, once every
// container is gone: the ones it declares and the engine holds under that name,
// then the relay link networks of its provider services. A network that stays
// in use, by containers the project does not own, is left in place and only
// said so; a network that fails to be removed does not stop the others, nor the
// other resources of the project.
func (r *reconciler) planDownNetworks() {
	gone := r.containersGone()
	for _, key := range slices.Sorted(maps.Keys(r.project.Networks)) {
		declared := r.project.Networks[key]
		if declared.External {
			continue
		}
		for _, observed := range r.observed.Networks[key] {
			if observed.Name != declared.Name {
				continue
			}
			r.planRemoveNetwork("network:"+key, observed, gone)
		}
	}
	for _, link := range r.observed.LinkNetworks {
		r.planRemoveNetwork("network:"+link.Name, link, gone)
	}
}

// planDownJobs plans the removal of the jobs the engine holds for the project,
// once every container is gone. A job that is gone already is tolerated, and
// one failing does not stop the others. Run history is kept.
func (r *reconciler) planDownJobs() {
	gone := r.containersGone()
	for _, job := range r.observed.Jobs {
		r.plan.AddNode(planning.Operation{
			Type:        planning.OpRemoveJob,
			ResourceID:  "job:" + job.Name,
			Cause:       "down requested",
			Name:        job.Name,
			ID:          job.Ref,
			KeepInUse:   true,
			Independent: true,
		}, "", gone...)
	}
}

// planDownImages plans the removal of the images of the project that `down` was
// asked to remove, once every container is gone: the tagged ones one by one, the
// dangling ones as a whole, as they have no name to tell them apart by. One that
// is in use, or gone, is left as it is and said so, and a failure does not stop
// the others.
func (r *reconciler) planDownImages() {
	gone := r.containersGone()
	for _, ref := range r.observed.TaggedImages {
		r.plan.AddNode(planning.Operation{
			Type:        planning.OpRemoveImage,
			ResourceID:  "image:" + ref,
			Cause:       "down requested",
			Name:        ref,
			KeepInUse:   true,
			Independent: true,
		}, "", gone...)
	}
	if len(r.observed.DanglingImages) > 0 {
		r.plan.AddNode(planning.Operation{
			Type:        planning.OpRemoveDanglingImages,
			ResourceID:  "images:dangling",
			Cause:       "down requested",
			Name:        "Dangling images",
			Images:      r.observed.DanglingImages,
			Independent: true,
		}, "", gone...)
	}
}

// planDownVolumes plans the removal of the named volumes of the project that
// `down --volumes` was asked to remove, once every container is gone. Which
// ones, and whom they belong to, is what the volumes observed say. One that is
// in use is left as it is and said so, and so is one the project does not own,
// by its label: a failure does not stop the others.
func (r *reconciler) planDownVolumes() {
	gone := r.containersGone()
	for _, key := range slices.Sorted(maps.Keys(r.observed.Volumes)) {
		for _, observed := range r.observed.Volumes[key] {
			r.plan.AddNode(planning.Operation{
				Type:        planning.OpRemoveVolume,
				ResourceID:  "volume:" + key,
				Cause:       "down requested",
				Name:        observed.Name,
				Owner:       observed.ProjectName,
				KeepInUse:   true,
				Independent: true,
			}, "", gone...)
		}
	}
}

func (r *reconciler) planRemoveNetwork(resourceID string, observed observedNetwork, after []*planning.PlanNode) {
	r.plan.AddNode(planning.Operation{
		Type:        planning.OpRemoveNetwork,
		ResourceID:  resourceID,
		Cause:       "down requested",
		Name:        observed.Name,
		ID:          observed.ID,
		KeepInUse:   true,
		Independent: true,
	}, "", after...)
}

// planRestartPhase plans `compose restart`: the containers of every service of
// the project are restarted in dependency order. The project is the one restart
// resolved, which holds the services to restart and the depends_on relations
// that restart follows (see prepareRestartProject); nothing here selects among
// them. Nothing else is touched: no network, no volume, nothing is created.
//
// It is a plan of the start phase: a service waits for the condition of its
// dependencies, which are start-phase nodes, once they are restarted.
func (r *reconciler) planRestartPhase() error {
	graph, err := r.serviceGraph()
	if err != nil {
		return err
	}
	return r.visitInDependencyOrder(graph, r.planServiceRestart)
}

// planServiceRestart plans the restart of every container of a service, after
// the dependencies it waits for: the replicas are restarted independently of one
// another, as the engine's concurrency bound allows. Services depending on this
// one wait for all of them, and for the wait nodes, which evaluate the
// dependencies even when the service has nothing to restart.
func (r *reconciler) planServiceRestart(service types.ServiceConfig) error {
	depNodes, err := r.startPhaseDependencies(service)
	if err != nil {
		return err
	}

	replicas := slices.SortedFunc(slices.Values(r.observed.Containers[service.Name]), func(a, b observedContainer) int {
		return cmp.Compare(a.Number, b.Number)
	})
	ends := depNodes
	if len(replicas) > 0 {
		ends = nil
	}
	for i := range replicas {
		ends = append(ends, r.planRestartContainer(service, &replicas[i], depNodes))
	}
	if len(ends) > 0 {
		r.startChainEnds[service.Name] = ends
	}
	return nil
}

// planRestartContainer plans the restart of one container: its pre_stop hooks,
// the restart, and its post_start hooks. The first two are one group for the
// progress display, which ends on Started as soon as the container is restarted;
// the post_start hooks run silently after it, as they always did. It returns the
// last node of the chain. A relay has no process for a hook to act on: it is
// restarted without them.
func (r *reconciler) planRestartContainer(service types.ServiceConfig, oc *observedContainer, deps []*planning.PlanNode) *planning.PlanNode {
	resID := serviceReplicaID(service.Name, oc.Number)
	group := "restart:" + strings.TrimPrefix(resID, "service:")

	prev := deps
	if hooks := r.planPreStop(resID, &oc.Summary, group, deps...); hooks != nil {
		hooks.Phase = planning.PhaseStart
		prev = []*planning.PlanNode{hooks}
	}
	restart := r.plan.AddNode(planning.Operation{
		Type:       planning.OpRestartContainer,
		ResourceID: resID,
		Cause:      "restart requested",
		Container:  &oc.Summary,
		Timeout:    r.options.Timeout,
		IgnoreGone: true,
	}, group, prev...)
	restart.Phase = planning.PhaseStart

	if len(service.PostStart) == 0 || isRelayContainer(oc.Summary) {
		return restart
	}
	serviceCopy := service
	post := r.plan.AddNode(planning.Operation{
		Type:       planning.OpRunPostStart,
		ResourceID: resID,
		Cause:      "post_start hooks",
		Service:    &serviceCopy,
		Container:  &oc.Summary,
	}, "", restart)
	post.Phase = planning.PhaseStart
	return post
}

// planPreStop adds the pre_stop hooks of the service of ctr to the plan, and
// returns their node: nil when there are none to run.
func (r *reconciler) planPreStop(resourceID string, ctr *container.Summary, group string, deps ...*planning.PlanNode) *planning.PlanNode {
	service, ok := r.serviceWithPreStopHooks(ctr)
	if !ok {
		return nil
	}
	return r.plan.AddNode(planning.Operation{
		Type:       planning.OpRunPreStop,
		ResourceID: resourceID,
		Cause:      "pre_stop hooks",
		Service:    &service,
		Container:  ctr,
	}, group, deps...)
}

// serviceWithPreStopHooks returns the service ctr belongs to when it declares
// pre_stop hooks to run in it. An orphan, whose service is not in the model,
// has none to run, and a relay has no process for a hook to act on.
func (r *reconciler) serviceWithPreStopHooks(ctr *container.Summary) (types.ServiceConfig, bool) {
	if ctr == nil || isRelayContainer(*ctr) {
		return types.ServiceConfig{}, false
	}
	service, ok := r.project.Services[ctr.Labels[api.ServiceLabel]]
	return service, ok && len(service.PreStop) > 0
}

// planRecreateContainer decomposes container recreation into 4 atomic operations:
// CreateContainer(tmpName) → StopContainer → RemoveContainer → RenameContainer
func (r *reconciler) planRecreateContainer(service types.ServiceConfig, oc *observedContainer, infraDeps []*planning.PlanNode) *planning.PlanNode {
	resID := serviceReplicaID(service.Name, oc.Number)
	group := fmt.Sprintf("recreate:%s:%d", service.Name, oc.Number)
	tmpName := recreateTmpName(oc.ID, naming.ContainerName(r.project.Name, service, oc.Number))
	serviceCopy := service // copy for pointer stability

	// Stop dependents first
	depStopNodes := r.planStopDependents(service)

	// All deps: infrastructure + dependent stops
	allDeps := append(slices.Clone(infraDeps), depStopNodes...)

	var inherited *container.Summary
	if r.options.Inherit {
		inherited = &oc.Summary
	}

	// 0. The pre_stop hooks of the container this replaces run before anything
	// is created: a hook that fails then leaves nothing behind, where a
	// replacement already created under its temporary name would be left for the
	// next up to trip on. The old container stays up from the end of its hooks
	// to its stop, the creation of the replacement included.
	//
	// A container an earlier stage of the plan already schedules a stop for has
	// its hooks there, which the creation waits for all the same.
	stopNode, alreadyStopped := r.stoppedByPlan[oc.ID]
	createDeps := allDeps
	if alreadyStopped {
		if hooks := preStopOf(stopNode); hooks != nil {
			createDeps = append(slices.Clone(allDeps), hooks)
		}
	} else if hooks := r.planPreStop(resID, &oc.Summary, group, allDeps...); hooks != nil {
		createDeps = []*planning.PlanNode{hooks}
	}

	// 1. Create new container with temporary name
	createNode := r.plan.AddNode(planning.Operation{
		Type:       planning.OpCreateContainer,
		ResourceID: resID,
		Cause:      "config changed (tmpName)",
		Service:    &serviceCopy,
		Inherited:  inherited,
		Number:     oc.Number,
		Name:       tmpName,
	}, group, createDeps...)

	// 2. Stop old container. If an earlier stage of the plan (e.g.
	// planRecreateNetwork) already scheduled a Stop for this container,
	// reuse it instead of emitting a second one against an already-stopped
	// container. The reused node carries no group, which is fine: the
	// recreate's group tracker still drives Working/Done from the create.
	if !alreadyStopped {
		stopNode = r.plan.AddNode(planning.Operation{
			Type:       planning.OpStopContainer,
			ResourceID: resID,
			Cause:      fmt.Sprintf("replaced by #%d", createNode.ID),
			Container:  &oc.Summary,
			Timeout:    r.options.Timeout,
		}, group, createNode)
		r.stoppedByPlan[oc.ID] = stopNode
	}

	// 3. Remove old container. The invariant is "new container exists before
	// old one is removed":
	//   - !alreadyStopped: stopNode is the one we just created with
	//     DependsOn=[createNode], so the chain remove → stop → create
	//     guarantees the invariant transitively.
	//   - alreadyStopped: stopNode comes from planRecreateNetwork and was
	//     emitted before createNode. The transitive guarantee no longer
	//     holds, so we add createNode to removeDeps explicitly. If anyone
	//     ever drops the stop → create edge from the !alreadyStopped case,
	//     they must add createNode here unconditionally.
	removeDeps := []*planning.PlanNode{stopNode}
	if alreadyStopped {
		removeDeps = append(removeDeps, createNode)
	}
	// If planRecreateNetworks scheduled reconnects for this container (network
	// recreation), let them complete before the old container is removed so the
	// reconnect does not race the removal.
	removeDeps = append(removeDeps, r.connectNodes[oc.ID]...)
	removeNode := r.plan.AddNode(planning.Operation{
		Type:       planning.OpRemoveContainer,
		ResourceID: resID,
		Cause:      fmt.Sprintf("replaced by #%d", createNode.ID),
		Container:  &oc.Summary,
	}, group, removeDeps...)

	// 4. Rename to final name. Link to the create node so the executor can
	// fetch the resulting container ID directly. Service is set so
	// execRenameContainer can refresh that container's entry in the live
	// containersByService view (OpWaitCondition and sibling create calls
	// read it by service name) once the rename actually lands — otherwise
	// they'd keep seeing the temporary name past this node.
	finalName := naming.ContainerName(r.project.Name, service, oc.Number)
	renameNode := r.plan.AddNode(planning.Operation{
		Type:         planning.OpRenameContainer,
		ResourceID:   resID,
		Cause:        "finalize recreate",
		Name:         finalName,
		Service:      &serviceCopy,
		CreateNodeID: createNode.ID,
	}, group, removeNode)

	return renameNode
}

// recreateTmpIDLen is the length of the short ID of the replaced container that
// prefixes the temporary name of its replacement.
const recreateTmpIDLen = 12

// recreateTmpName is the name a replacement container goes by until the old one
// is gone: the short ID of the container it replaces, then the canonical name.
func recreateTmpName(oldID, canonicalName string) string {
	return fmt.Sprintf("%s_%s", oldID[:min(recreateTmpIDLen, len(oldID))], canonicalName)
}

// isRecreateTmpName reports whether name is what recreateTmpName gives the
// replacement of a container of canonicalName.
func isRecreateTmpName(name, canonicalName string) bool {
	prefix, rest, ok := strings.Cut(name, "_")
	if !ok || rest != canonicalName || len(prefix) != recreateTmpIDLen {
		return false
	}
	_, err := hex.DecodeString(prefix)
	return err == nil
}

// planRestoreNames plans the rename of the up-to-date containers an interrupted
// recreate left under their temporary name to the canonical one
// (docker/compose#13611).
//
// The rename waits for the containers of the service holding the canonical name
// to be removed by the scale-down. It is skipped when one of them stays, kept or
// recreated: the name is not free. Only a name conflict is tolerated, as a
// container Compose does not know of may hold the name.
//
// The node is registered nowhere: the start phase reaches the container by its
// ID, whatever its name.
func (r *reconciler) planRestoreNames(service types.ServiceConfig, containers []observedContainer, upToDate []*observedContainer, removedByID map[string]*planning.PlanNode) {
	for _, oc := range upToDate {
		canonical := naming.ContainerName(r.project.Name, service, oc.Number)
		if !isRecreateTmpName(oc.Name, canonical) {
			continue
		}
		deps, free := nodesFreeingName(containers, canonical, removedByID)
		if !free {
			continue
		}
		serviceCopy := service // copy for pointer stability
		r.plan.AddNode(planning.Operation{
			Type:       planning.OpRenameContainer,
			ResourceID: serviceReplicaID(service.Name, oc.Number),
			Cause:      "restore canonical name",
			Name:       canonical,
			Service:    &serviceCopy,
			Container:  &oc.Summary,
			BestEffort: true,
		}, "", deps...)
	}
}

// nodesFreeingName returns the nodes that remove the containers holding name,
// and whether the plan frees it: false when one of them is not removed.
func nodesFreeingName(containers []observedContainer, name string, removedByID map[string]*planning.PlanNode) ([]*planning.PlanNode, bool) {
	var nodes []*planning.PlanNode
	for _, holder := range containers {
		if holder.Name != name {
			continue
		}
		node, removed := removedByID[holder.ID]
		if !removed {
			return nil, false
		}
		nodes = append(nodes, node)
	}
	return nodes, true
}

// planStopDependents plans stop operations for containers of services that
// depend on the given service with restart: true. Each emitted Stop is
// recorded in stoppedByPlan so a later planRecreateContainer for the same
// dependent reuses it instead of emitting a duplicate Stop.
func (r *reconciler) planStopDependents(service types.ServiceConfig) []*planning.PlanNode {
	dependents := r.project.GetDependentsForService(service, func(dep types.ServiceDependency) bool {
		return dep.Restart
	})
	var nodes []*planning.PlanNode
	for _, depName := range dependents {
		for i, oc := range r.observed.Containers[depName] {
			if _, already := r.stoppedByPlan[oc.ID]; already {
				continue
			}
			node := r.planStop(planning.Operation{
				Type:       planning.OpStopContainer,
				ResourceID: serviceReplicaID(depName, oc.Number),
				Cause:      fmt.Sprintf("dependency %s being recreated", service.Name),
				Container:  &r.observed.Containers[depName][i].Summary,
				Timeout:    r.options.Timeout,
			})
			r.stoppedByPlan[oc.ID] = node
			nodes = append(nodes, node)
		}
	}
	return nodes
}

// infrastructureDeps returns the plan nodes that a container creation for this
// service should depend on: network creates and volume creates that the service
// references, plus the last node of dependency services.
func (r *reconciler) infrastructureDeps(service types.ServiceConfig) []*planning.PlanNode {
	var deps []*planning.PlanNode
	// Sort map keys for deterministic plan output in tests
	for _, net := range slices.Sorted(maps.Keys(service.Networks)) {
		if node, ok := r.networkNodes[net]; ok {
			deps = append(deps, node)
		}
	}
	for _, vol := range service.Volumes {
		if vol.Type == string(mmount.TypeVolume) && vol.Source != "" {
			if node, ok := r.volumeNodes[vol.Source]; ok {
				deps = append(deps, node)
			}
		}
	}
	for _, depName := range slices.Sorted(maps.Keys(service.DependsOn)) {
		if node, ok := r.serviceNodes[depName]; ok && node != nil {
			deps = append(deps, node)
		}
	}
	return deps
}

// sortContainers orders the slice so that, read from the front, up-to-date
// containers come first in ascending replica-number order, followed by the
// containers that must be recreated (the comparator sorts obsolete-first and
// number-descending, then the slice is reversed). Scale-down trims the tail
// of this slice (i >= expected in reconcileService), so this ordering is what
// guarantees that obsolete containers and the highest replica numbers are
// removed first while low-numbered healthy replicas survive.
//
// mustRecreate is evaluated once per container before sorting to avoid
// quadratic re-evaluation in the comparator.
func (r *reconciler) sortContainers(containers []observedContainer, service types.ServiceConfig, expectedHash string, parentRecreated bool, policy string) {
	obsolete := make(map[string]bool, len(containers))
	for _, oc := range containers {
		obsolete[oc.ID] = r.mustRecreate(service, expectedHash, parentRecreated, oc, policy)
	}
	sort.Slice(containers, func(i, j int) bool {
		obsi, obsj := obsolete[containers[i].ID], obsolete[containers[j].ID]
		if obsi != obsj {
			return obsi // obsolete first
		}
		// preserve low container numbers
		if containers[i].Number != containers[j].Number {
			return containers[i].Number > containers[j].Number
		}
		return containers[i].Summary.Created < containers[j].Summary.Created
	})
	slices.Reverse(containers)
}

// reconcileOrphans plans stop + remove for orphaned containers.
func (r *reconciler) reconcileOrphans() {
	for i, oc := range r.observed.Orphans {
		stopNode := r.planStop(planning.Operation{
			Type:       planning.OpStopContainer,
			ResourceID: "orphan:" + oc.Name,
			Cause:      "orphaned container",
			Container:  &r.observed.Orphans[i].Summary,
			Timeout:    r.options.Timeout,
		})
		r.plan.AddNode(planning.Operation{
			Type:       planning.OpRemoveContainer,
			ResourceID: "orphan:" + oc.Name,
			Cause:      "orphaned container",
			Container:  &r.observed.Orphans[i].Summary,
		}, "", stopNode)
	}
}

// observedSummaries returns the raw container.Summary list for a service,
// needed by nextContainerNumber which expects []container.Summary.
func (r *reconciler) observedSummaries(serviceName string) []container.Summary {
	observedContainers := r.observed.Containers[serviceName]
	result := make([]container.Summary, len(observedContainers))
	for i, oc := range observedContainers {
		result[i] = oc.Summary
	}
	return result
}
