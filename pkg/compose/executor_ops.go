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
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/stringid"
	"github.com/sirupsen/logrus"

	jobsv0 "github.com/docker/compose/v5/internal/jobsapi"
	"github.com/docker/compose/v5/internal/planning"
	"github.com/docker/compose/v5/internal/progress"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/utils"
)

// --- Network operations ---

func (exec *planExecutor) execCreateNetwork(ctx context.Context, op planning.Operation) error {
	return exec.compose.createNetwork(ctx, op.Network)
}

func (exec *planExecutor) execRemoveNetwork(ctx context.Context, op planning.Operation) error {
	_, err := exec.compose.apiClient().NetworkRemove(ctx, op.Name, client.NetworkRemoveOptions{})
	// A best-effort removal (old network on a rename) tolerates the network
	// still being in use — Docker reports that as a conflict, or as forbidden
	// ("has active endpoints"). Any other error (transport failure, Moby API
	// error, ...) is still propagated. Forbidden is broader than in use, so the
	// warning says what the engine answered.
	if err != nil && op.BestEffort && (errdefs.IsConflict(err) || errdefs.IsPermissionDenied(err)) {
		logrus.Warnf("network %s was left in place (%v); remove it manually once no container is attached", op.Name, err)
		return nil
	}
	return err
}

// execRemoveNetworkKeepInUse removes a network of a project that is torn down. A
// network that has gone since it was listed, or that containers still use —
// typically containers outside the project, which `down` leaves running — stays
// as it is: the row ends on a warning, which says what holds it, and not on a
// failure.
func (exec *planExecutor) execRemoveNetworkKeepInUse(ctx context.Context, node *planning.PlanNode) error {
	op := node.Operation
	id := cmp.Or(op.ID, op.Name)
	row := progressName(op)
	kept := func(text string, details ...string) {
		outcome := progress.New(row, api.Warning, text, details...)
		exec.pctx.set(node.ID, operationResult{Outcome: &outcome})
	}

	inspected, err := exec.compose.apiClient().NetworkInspect(ctx, id, client.NetworkInspectOptions{})
	if errdefs.IsNotFound(err) {
		kept("No resource found to remove")
		return nil
	}
	if err != nil {
		return err
	}
	if attached := inspected.Network.Containers; len(attached) > 0 {
		kept("Resource is still in use", "by "+attachedContainerNames(attached))
		return nil
	}

	_, err = exec.compose.apiClient().NetworkRemove(ctx, id, client.NetworkRemoveOptions{})
	switch {
	case errdefs.IsNotFound(err):
		kept("No resource found to remove")
	case errdefs.IsConflict(err):
		kept("Resource is still in use")
	case err != nil:
		return fmt.Errorf("failed to remove network %s: %w", op.Name, err)
	}
	return nil
}

// execRemoveJob removes a job from the engine's jobs registry. Run history is
// kept by default.
func (exec *planExecutor) execRemoveJob(ctx context.Context, node *planning.PlanNode) error {
	if exec.compose.dryRun {
		return nil // see registerScheduledJobs
	}
	jc, err := exec.compose.jobsClient()
	if err != nil {
		return err
	}
	err = jobsv0.MapError(jc.Remove(ctx, &jobsv0.RemoveRequest{JobRef: node.Operation.ID}))
	return exec.keepRemovalOutcome(node, err)
}

// execRemoveImage removes an image of the project, by reference.
func (exec *planExecutor) execRemoveImage(ctx context.Context, node *planning.PlanNode) error {
	_, err := exec.compose.apiClient().ImageRemove(ctx, node.Operation.Name, client.ImageRemoveOptions{})
	return exec.keepRemovalOutcome(node, err)
}

// keepRemovalOutcome ends the row of a removal that found its resource in use,
// or gone, on a warning and not on a failure, as a teardown always did: it is the
// outcome of the removal and the resource is left as it is. Any other error is
// the failure of the node.
func (exec *planExecutor) keepRemovalOutcome(node *planning.PlanNode, err error) error {
	stillInUse, alreadyGone := classifyRemovalError(err)
	row := progressName(node.Operation)
	switch {
	case stillInUse:
		outcome := progress.New(row, api.Warning, "Resource is still in use")
		exec.pctx.set(node.ID, operationResult{Outcome: &outcome})
	case alreadyGone:
		outcome := progress.New(row, api.Done, "Warning: No resource found to remove")
		exec.pctx.set(node.ID, operationResult{Outcome: &outcome})
	default:
		return err
	}
	return nil
}

// attachedContainerNames lists the containers keeping a network in use, so the
// "still in use" warning tells the user what to stop or disconnect.
func attachedContainerNames(endpoints map[string]network.EndpointResource) string {
	names := make([]string, 0, len(endpoints))
	for id, ep := range endpoints {
		name := ep.Name
		if name == "" {
			name = stringid.TruncateID(id)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

func (exec *planExecutor) execDisconnectNetwork(ctx context.Context, op planning.Operation) error {
	_, err := exec.compose.apiClient().NetworkDisconnect(ctx, op.Name, client.NetworkDisconnectOptions{
		Container: op.Container.ID,
		Force:     true,
	})
	return err
}

// execConnectNetwork reconnects a container kept across a network recreate. The
// endpoint on the removed network is gone, so the container gets the endpoint
// settings it got at creation (aliases, fixed addresses, mac_address, ...).
func (exec *planExecutor) execConnectNetwork(ctx context.Context, op planning.Operation) error {
	service := *op.Service
	links, err := exec.compose.getLinks(ctx, exec.project.Name, service, op.Number)
	if err != nil {
		return err
	}
	// Network aliases are always used, as in execCreateContainer.
	endpoint, err := createEndpointSettings(exec.project, service, op.Number, op.NetworkKey, links, true)
	if err != nil {
		return err
	}
	_, err = exec.compose.apiClient().NetworkConnect(ctx, op.Name, client.NetworkConnectOptions{
		Container:      op.Container.ID,
		EndpointConfig: endpoint,
	})
	return err
}

// --- Volume operations ---

func (exec *planExecutor) execCreateVolume(ctx context.Context, op planning.Operation) error {
	return exec.compose.createVolume(ctx, *op.Volume)
}

func (exec *planExecutor) execRemoveVolume(ctx context.Context, op planning.Operation) error {
	_, err := exec.compose.apiClient().VolumeRemove(ctx, op.Name, client.VolumeRemoveOptions{Force: true})
	return err
}

// execRemoveVolumeOfProject removes a named volume of a project that is torn
// down. A volume declared with an explicit name can belong to another project
// sharing that name, or have been created outside Compose: up only reuses such a
// volume (see ownedConfigHash), so down must not remove it either, and the row
// says why. A volume still in use, or gone, is left as it is.
func (exec *planExecutor) execRemoveVolumeOfProject(ctx context.Context, node *planning.PlanNode) error {
	op := node.Operation
	if op.Owner != exec.project.Name {
		reason := fmt.Sprintf("Volume belongs to project %q", op.Owner)
		if op.Owner == "" {
			reason = "Volume was not created by Docker Compose"
		}
		outcome := progress.New(progressName(op), api.Warning, "Skipped", reason)
		exec.pctx.set(node.ID, operationResult{Outcome: &outcome})
		return nil
	}
	_, err := exec.compose.apiClient().VolumeRemove(ctx, op.Name, client.VolumeRemoveOptions{Force: true})
	return exec.keepRemovalOutcome(node, err)
}

// --- Container operations ---

func (exec *planExecutor) execCreateContainer(ctx context.Context, node *planning.PlanNode) error {
	op := node.Operation
	service := *op.Service
	// Detach VolumesFrom from the source slice: resolveServiceReferences mutates
	// entries in place, and the shallow struct copy still shares the backing array.
	service.VolumesFrom = slices.Clone(op.Service.VolumesFrom)

	// Resolve service references (network_mode, ipc, pid, volumes_from) to
	// actual container IDs from the in-memory view, which already includes
	// any containers created by earlier plan nodes.
	exec.containersMu.Lock()
	err := resolveServiceReferences(&service, exec.containersByService)
	exec.containersMu.Unlock()
	if err != nil {
		return err
	}

	labels := mergeLabels(service.Labels, service.CustomLabels)
	if op.Inherited != nil {
		// This is a recreate: add the replace label
		replacedName := op.Service.ContainerName
		if replacedName == "" {
			replacedName = fmt.Sprintf("%s%s%d", op.Service.Name, api.Separator, op.Number)
		}
		labels = labels.Add(api.ContainerReplaceLabel, replacedName)
	}

	options := createOptions{
		AutoRemove:        false,
		AttachStdin:       false,
		UseNetworkAliases: true,
		Labels:            labels,
	}
	ctr, err := exec.compose.createMobyContainer(ctx, exec.project, service, op.Name, op.Number, op.Inherited, options)
	if err != nil {
		return err
	}

	exec.pctx.set(node.ID, operationResult{
		ContainerID:   ctr.ID,
		ContainerName: op.Name,
	})

	// Make the new container visible to subsequent execCreateContainer calls
	// that resolve service references against op.Service.Name.
	exec.containersMu.Lock()
	exec.containersByService[op.Service.Name] = append(exec.containersByService[op.Service.Name], ctr)
	exec.containersMu.Unlock()
	return nil
}

// execStartContainer starts a container. A bare operation (no Service —
// today only the create phase's exceptional-state restart of a paused/dead
// container) is a plain ContainerStart. A start-phase operation (Service set)
// performs the full service start — secret/config injection right before
// ContainerStart; its target resolves
// either from the observed container or, for a replica the plan itself
// creates, from the CreateContainer node's result (the same mechanism
// OpRenameContainer already uses).
func (exec *planExecutor) execStartContainer(ctx context.Context, op planning.Operation) error {
	if op.Service == nil {
		unlock := exec.compose.lockStart(ctx)
		defer unlock()
		_, err := exec.compose.apiClient().ContainerStart(ctx, op.Container.ID, client.ContainerStartOptions{})
		return err
	}

	// run()'s failedDependency check (see its comment) already keeps this
	// node from ever reaching here when a direct dependency of this replica's
	// chain (a wait, pre_start) failed for a genuine reason — that window is
	// closed, not just narrowed. This guard stays as defense in depth for
	// everything else that can cancel ctx: an unrelated branch of the same
	// plan failing, or an external cancellation/timeout. Redundant for the
	// direct-dependency case, authoritative for those others.
	if err := ctx.Err(); err != nil {
		return err
	}

	id, err := exec.resolveContainerID(op)
	if err != nil {
		return err
	}
	if err := exec.compose.injectSecrets(ctx, exec.project, *op.Service, id); err != nil {
		return err
	}
	if err := exec.compose.injectConfigs(ctx, exec.project, *op.Service, id); err != nil {
		return err
	}

	unlock := exec.compose.lockStart(ctx)
	defer unlock()
	_, err = exec.compose.apiClient().ContainerStart(ctx, id, client.ContainerStartOptions{})
	return err
}

// resolveContainerID returns the ID of the container an operation targets:
// the observed container when the reconciler already had one, otherwise the
// result of the CreateContainer node it references.
func (exec *planExecutor) resolveContainerID(op planning.Operation) (string, error) {
	if op.Container != nil {
		return op.Container.ID, nil
	}
	res := exec.pctx.get(op.CreateNodeID)
	if res.ContainerID == "" {
		return "", fmt.Errorf("internal: no materialized container for %s", op.ResourceID)
	}
	return res.ContainerID, nil
}

// resolveContainerSummary is resolveContainerID plus the rest of the
// container.Summary that hook execution (runHook) needs — preferring the
// observed container, falling back to the live view populated by the create
// node execCreateContainer already ran (a dependency of every start-phase
// node targeting that replica).
func (exec *planExecutor) resolveContainerSummary(op planning.Operation) (container.Summary, error) {
	if op.Container != nil {
		return *op.Container, nil
	}
	id, err := exec.resolveContainerID(op)
	if err != nil {
		return container.Summary{}, err
	}
	exec.containersMu.Lock()
	defer exec.containersMu.Unlock()
	for _, c := range exec.containersByService[op.Service.Name] {
		if c.ID == id {
			return c, nil
		}
	}
	return container.Summary{ID: id, Names: []string{"/" + exec.pctx.get(op.CreateNodeID).ContainerName}}, nil
}

// execWaitCondition polls the dependency service named by the operation
// until it satisfies the declared depends_on condition or the context ends —
// the plan-side equivalent of one waitDependencies edge, reusing the exact
// same polling primitive (waitDependency) and per-condition checks as
// waitDependencies, so events and error messages cannot drift between the
// two. required: false dependencies are marked BestEffort by the
// reconciler: a missing dependency or a failed/timed-out condition is then a
// warning, not a plan failure — matching waitDependencies' own
// optional-dependency handling.
//
// This applies no timeout of its own -- ctx is used exactly as given,
// already wrapped (or not) by executeNode's OpWaitCondition dispatch in
// executor.go. origCtx is ctx as it stood right before that wrap, passed
// through unchanged to waitDependency, which needs it to tell its own wait
// timeout apart from an inherited deadline (see its doc comment).
// planExecutor.waitTimeout (set by upDetached and start) is what gives this
// node its own fresh per-wait window, without also bounding unrelated Create
// or Start work the way wrapping the whole plan's ctx would.
func (exec *planExecutor) execWaitCondition(ctx, origCtx context.Context, op planning.Operation) error {
	s := exec.compose
	exec.containersMu.Lock()
	waitingFor := exec.containersByService[op.Name].filter(isNotOneOff, isNotHookContainer)
	exec.containersMu.Unlock()

	config := types.ServiceDependency{Condition: op.Condition, Required: !op.BestEffort}

	if len(waitingFor) == 0 {
		if config.Required {
			return fmt.Errorf("missing dependency %s", op.Name)
		}
		logrus.Warnf("missing dependency %s", op.Name)
		return nil
	}

	s.events.On(containerEvents(waitingFor, progress.Waiting)...)
	// The wait node is shared across every dependent awaiting the same
	// (dependency, condition) pair (see waitConditionNode), so no single
	// requester name would be accurate; op.ResourceID identifies the wait
	// itself instead. waitDependency only ever reads this for one
	// practically unreachable log line (an unsupported depends_on condition,
	// filtered out before a plan is ever built).
	//
	reached, err := s.waitDependencyReached(ctx, origCtx, op.ResourceID, op.Name, config, waitingFor)
	if err == nil && !reached {
		return &waitInterrupted{}
	}
	if err != nil && errors.Is(ctx.Err(), context.Canceled) && errors.Is(err, context.Canceled) {
		// a required dependency's check that failed because ctx was canceled
		// meanwhile (an inspection cut short) is no failure of the dependency:
		// the wait is interrupted all the same
		return &waitInterrupted{cause: err}
	}
	return err
}

// execRunPreStart runs the service's pre_start hooks against the runner
// containers the create phase prepared (see execCreateHookContainer). The
// "once per service, no replica running at observation" rule is a plan-time
// decision; this re-checks the daemon first so a replica started in the
// window between observation and execution — the drift the plan design
// accepts — skips a second, redundant run of the hooks rather than erroring
// on runners already consumed.
func (exec *planExecutor) execRunPreStart(ctx context.Context, op planning.Operation) error {
	// Same relationship to run()'s failedDependency check as
	// execStartContainer's guard above (see its comment): closed for this
	// node's own direct dependency (the replica's create node) failing,
	// defense in depth for everything else that can cancel ctx.
	if err := ctx.Err(); err != nil {
		return err
	}

	running, err := exec.compose.getContainers(ctx, exec.project.Name, oneOffExclude, false, op.Service.Name)
	if err != nil {
		return err
	}
	if len(running) > 0 {
		logrus.Debugf("skipping pre_start hooks of service %s: a replica is already running", op.Service.Name)
		return nil
	}
	return exec.compose.runPreStart(ctx, exec.project, *op.Service, exec.listener)
}

// execRunPostStart runs the service's post_start hooks against the replica
// the start chain just brought up.
func (exec *planExecutor) execRunPostStart(ctx context.Context, op planning.Operation) error {
	// Same relationship to run()'s failedDependency check as
	// execStartContainer's guard above (see its comment): closed for this
	// node's own direct dependency (StartContainer) failing, defense in depth
	// for everything else that can cancel ctx.
	if err := ctx.Err(); err != nil {
		return err
	}
	// the restart of this replica found it removed: no process to run the hooks in
	if op.Container != nil {
		if _, gone := exec.gone.Load(op.Container.ID); gone {
			return nil
		}
	}

	ctr, err := exec.resolveContainerSummary(op)
	if err != nil {
		return err
	}
	for _, hook := range op.Service.PostStart {
		if err := exec.compose.runHook(ctx, ctr, *op.Service, hook, exec.listener); err != nil {
			return err
		}
	}
	return nil
}

// execRunPreStop runs the pre_stop hooks of the container the stop that depends
// on this node is about to stop. A container that has no process to run them in
// (stopped, paused) skips them, and one that is gone leaves the stop to report
// it, as it would have without hooks.
func (exec *planExecutor) execRunPreStop(ctx context.Context, op planning.Operation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return exec.compose.runPreStopHooks(ctx, *op.Container, op.Service, exec.listener)
}

// execStopContainer stops a container. One that was removed since it was listed
// is already stopped: that is not an error.
func (exec *planExecutor) execStopContainer(ctx context.Context, op planning.Operation) error {
	_, err := exec.compose.apiClient().ContainerStop(ctx, op.Container.ID, client.ContainerStopOptions{
		Timeout: utils.DurationSecondToInt(op.Timeout),
	})
	if op.IgnoreGone && errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// execRestartContainer restarts a container with the engine's own restart: the
// container is stopped, with the timeout it is given, and started again, which
// keeps it (its filesystem, its networks) as it is. A container removed since it
// was listed has nothing left to restart: that is not an error, and its
// post_start hooks are skipped.
func (exec *planExecutor) execRestartContainer(ctx context.Context, op planning.Operation) error {
	_, err := exec.compose.apiClient().ContainerRestart(ctx, op.Container.ID, client.ContainerRestartOptions{
		Timeout: utils.DurationSecondToInt(op.Timeout),
	})
	if op.IgnoreGone && errdefs.IsNotFound(err) {
		exec.gone.Store(op.Container.ID, struct{}{})
		return nil
	}
	return err
}

func (exec *planExecutor) execRemoveContainer(ctx context.Context, op planning.Operation) error {
	_, err := exec.compose.apiClient().ContainerRemove(ctx, op.Container.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: op.RemoveVolumes})
	if err != nil && op.IgnoreGone && (errdefs.IsNotFound(err) || errdefs.IsConflict(err)) {
		err = nil
	}
	if err != nil {
		if op.BestEffort {
			// warn-only removal (stale pre_start hook runner): the container
			// stays visible to the operator, the plan carries on — and the
			// live view below keeps it, since it was not removed
			logrus.Warnf("failed to remove %s: %v", op.ResourceID, err)
			return nil
		}
		return err
	}
	// Why: a dependent service's create may resolve `network_mode: service:X`
	// (or volumes_from / ipc / pid) against the live view. Containers.sorted()
	// orders by canonical name; without this drop, a just-removed container
	// can still win the lookup and the dependent receives a container:<id>
	// reference that no longer exists in the daemon.
	svcName := op.Container.Labels[api.ServiceLabel]
	exec.containersMu.Lock()
	exec.containersByService[svcName] = slices.DeleteFunc(
		exec.containersByService[svcName],
		func(c container.Summary) bool { return c.ID == op.Container.ID },
	)
	exec.containersMu.Unlock()
	return nil
}

// execCreateHookContainer creates the runner container for one pre_start hook.
// The target replica — whose volumes the hook shares via VolumesFrom — is
// resolved from the live view at execution time: the node depends on every
// container operation of its service, so the view is final here, and the
// lowest-numbered replica matches the one the start phase hands the hooks.
func (exec *planExecutor) execCreateHookContainer(ctx context.Context, node *planning.PlanNode) error {
	// A dependency's done-channel also closes on failure: when a replica
	// create failed and canceled the run, bail out on the cancellation
	// instead of reporting the empty live view as an internal error.
	if err := ctx.Err(); err != nil {
		return err
	}
	op := node.Operation
	service := *op.Service
	exec.containersMu.Lock()
	replicas := slices.Clone(exec.containersByService[service.Name])
	exec.containersMu.Unlock()
	if len(replicas) == 0 {
		return fmt.Errorf("internal: no %q container to attach pre_start hook %d to", service.Name, op.HookIndex)
	}
	target := lowestNumberedContainer(replicas)
	created, err := exec.compose.createPreStartContainer(ctx, exec.project, service, target, op.HookIndex, op.Name)
	if err != nil {
		return err
	}
	// Recorded for uniformity with execCreateContainer — every create
	// operation publishes its result. No plan operation consumes a hook
	// runner's entry today: the start phase rediscovers runners through
	// listPreStartRunners, by design.
	exec.pctx.set(node.ID, operationResult{
		ContainerID:   created.ID,
		ContainerName: op.Name,
	})
	return nil
}

func (exec *planExecutor) execRenameContainer(ctx context.Context, node *planning.PlanNode) error {
	op := node.Operation
	// A rename that follows a create targets the container it created; one
	// that carries a container targets that existing one.
	var targetID string
	switch {
	case op.CreateNodeID != 0:
		targetID = exec.pctx.get(op.CreateNodeID).ContainerID
		if targetID == "" {
			return fmt.Errorf("internal: rename node #%d: create node #%d returned empty ID", node.ID, op.CreateNodeID)
		}
	case op.Container != nil:
		targetID = op.Container.ID
	default:
		return fmt.Errorf("internal: rename node #%d missing CreateNodeID or Container", node.ID)
	}
	_, err := exec.compose.apiClient().ContainerRename(ctx, targetID, client.ContainerRenameOptions{
		NewName: op.Name,
	})
	if err != nil {
		if op.BestEffort && errdefs.IsConflict(err) {
			// the name is held by another container: this one stays under its
			// own, the plan carries on
			logrus.Warnf("failed to rename %s to %s: %v", op.ResourceID, op.Name, err)
			return nil
		}
		return err
	}
	// Update the create node's own result in place rather than publishing a
	// separate entry under this node's ID: plannedReplica deliberately keeps
	// every start-phase reference (resolveContainerID, groupEventName)
	// pointed at CreateNodeID, not at this rename node, so they all see the
	// rename take effect without each needing their own case for "was this
	// replica's container ever renamed". The ID is unchanged by a rename;
	// only the name this node is renaming-TO replaces the create's own
	// temporary one.
	if op.CreateNodeID != 0 {
		exec.pctx.set(op.CreateNodeID, operationResult{ContainerID: targetID, ContainerName: op.Name})
	}

	// execCreateContainer published this container into the live view under
	// its temporary name (the only name it had at that point); refresh it in
	// place now that the rename landed, or OpWaitCondition and any sibling
	// execCreateContainer resolving a service reference keep seeing the
	// temporary one for the rest of the plan's execution.
	if op.Service != nil {
		exec.containersMu.Lock()
		found := false
		for i, ctr := range exec.containersByService[op.Service.Name] {
			if ctr.ID == targetID {
				exec.containersByService[op.Service.Name][i].Names = []string{"/" + op.Name}
				found = true
				break
			}
		}
		exec.containersMu.Unlock()
		if !found {
			// Shouldn't happen: the DAG guarantees execCreateContainer's
			// append ran before this node does. Logged rather than silently
			// skipped, so a future regression that breaks that invariant is
			// at least visible instead of just quietly serving the
			// temporary name downstream again.
			logrus.Warnf("execRenameContainer: container %s not found in live view for service %s; dependents may see the stale temporary name", targetID, op.Service.Name)
		}
	}
	return nil
}
