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
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/stringid"
	"github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/docker/compose/v5/internal/concurrency"
	"github.com/docker/compose/v5/internal/depgraph"
	"github.com/docker/compose/v5/internal/naming"
	"github.com/docker/compose/v5/internal/progress"
	"github.com/docker/compose/v5/pkg/api"
)

type downOp func() error

// limitedDownOp gates fn on the shared limiter: it runs once it holds a slot of it.
func limitedDownOp(ctx context.Context, limiter *semaphore.Weighted, fn func() error) downOp {
	return func() error {
		if err := concurrency.Acquire(ctx, limiter); err != nil {
			return err
		}
		defer concurrency.Release(limiter)
		return fn()
	}
}

func (s *composeService) Down(ctx context.Context, projectName string, options api.DownOptions) error {
	return Run(ctx, func(ctx context.Context) error {
		return s.down(ctx, strings.ToLower(projectName), options)
	}, "down", s.events)
}

func (s *composeService) down(ctx context.Context, projectName string, options api.DownOptions) error {
	// validate before touching anything: failing on a bad image prune mode
	// after containers are already removed would leave the teardown half done
	if err := options.Validate(); err != nil {
		return err
	}

	resourceToRemove := false

	include := oneOffExclude
	if options.RemoveOrphans {
		// down stops the application: one-off containers — RUNNING ones
		// included — are part of what goes down. Those attached to a declared
		// service are stopped/removed by the per-service loop below (they
		// match isService); the orphan branch at the end catches the
		// remainder (finished one-offs and model-absent services — see
		// isOrphaned). This is deliberately broader than `up
		// --remove-orphans`, which only cleans up FINISHED one-offs and never
		// kills a live `compose run` session.
		include = oneOffInclude
	}
	containers, err := s.getContainers(ctx, projectName, include, true)
	if err != nil {
		return err
	}

	project, err := s.projectOrFromResources(ctx, options.Project, containers, projectName)
	if err != nil {
		return err
	}
	s.loadJobsToRemove(ctx, project, projectName, options)

	// keep only the requested services that exist in the model
	var services []string
	for _, service := range options.Services {
		if _, err := project.GetService(service); err != nil {
			if options.Project != nil {
				// ran with an explicit compose.yaml file, so we should not ignore
				return err
			}
			// ran without an explicit compose.yaml file, so can't distinguish typo vs container already removed
			continue
		}
		services = append(services, service)
	}

	if len(options.Services) > 0 && len(services) == 0 {
		logrus.Infof("Any of the services %v not running in project %q", options.Services, projectName)
		return nil
	}

	options.Services = services

	var imageProject *types.Project
	if options.Images != api.ImagePruneNone {
		imageProject, err = project.WithSelectedServices(options.Services, types.IncludeDependents)
		if err != nil {
			return err
		}
	}

	if len(containers) > 0 {
		resourceToRemove = true
	}

	// shared across services: a limiter per service would let every independent
	// service run maxConcurrency operations at once, past the overall budget.
	limiter := concurrency.NewLimiter(s.maxConcurrency)

	// the services a scoped down tears down: the ones asked for and those that
	// depend on them, whose volumes are therefore not kept for them
	var tornDown []string
	if len(options.Services) > 0 {
		graph, err := depgraph.NewGraph(project, depgraph.ServiceStarted)
		if err != nil {
			return err
		}
		tornDown = graph.WithDependents(options.Services)
	}

	// the retained hook containers are a best-effort sweep, as they were once the
	// others were gone: not listing them must not leave the containers of the
	// project running
	hookContainers, hookErr := s.preStartHookContainers(ctx, projectName, options.Services)

	// the containers go first, as a plan: those of the services in reverse
	// dependency order, then the orphans, then the retained hook containers.
	// What comes next (networks, jobs, images, volumes) is only done once they
	// are all gone.
	observed := downObservedState(project, containers, hookContainers)
	plan, err := reconcile(ctx, project, observed, ReconcileOptions{
		Scope:         ScopeDown,
		Services:      options.Services,
		Timeout:       options.Timeout,
		RemoveVolumes: options.Volumes,
		RemoveOrphans: options.RemoveOrphans,
	}, s.prompt)
	if err != nil {
		return err
	}
	if err := s.newPlanExecutor(project, observed).run(ctx, plan); err != nil {
		return errors.Join(err, hookErr)
	}
	if hookErr != nil {
		return hookErr
	}

	ops := s.ensureNetworksDown(ctx, project, limiter)
	ops = append(ops, s.ensureRelayLinkNetworksDown(ctx, project, limiter)...)
	// unlike a network, which stays while a container still uses it, nothing
	// keeps a job that a partial down must leave alone
	if len(options.Services) == 0 {
		ops = append(ops, s.ensureJobsDown(ctx, project)...)
	}

	if imageProject != nil {
		ops = append(ops, s.ensureImagesDown(ctx, imageProject, options, limiter)...)
	}

	if options.Volumes {
		scoped := len(options.Services) > 0
		ops = append(ops, s.ensureVolumesDown(ctx, project, scoped, tornDown, limiter)...)
	}

	if !resourceToRemove && len(ops) == 0 {
		logrus.Warnf("Warning: No resource found to remove for project %q.", projectName)
	}

	// ops dispatch itself is intentionally unbounded: each op already gates
	// its own engine call(s) on the shared limiter (network/volume ops
	// directly, image ops internally via their own concurrency.ForEach call),
	// so bounding this dispatch too on the same limiter would have an op
	// hold a slot for its own fan-out to acquire from -- deadlocking once
	// enough ops are in flight to exhaust it (see
	// TestDown_NetworkAndImageRemovalShareConcurrencyBudget).
	var eg errgroup.Group
	for _, op := range ops {
		eg.Go(op)
	}
	return eg.Wait()
}

// A scoped down, run with services given, keeps a volume that a service other
// than the ones it tore down uses: the engine refuses to remove it only while a
// container holds it. scoped is explicit rather than inferred from services, so
// that a scoped down with no service torn down keeps every volume in use instead
// of removing them all.
func (s *composeService) ensureVolumesDown(ctx context.Context, project *types.Project, scoped bool, services []string, limiter *semaphore.Weighted) []downOp {
	var ops []downOp
	for key, vol := range project.Volumes {
		if vol.External {
			continue
		}
		if scoped && usedByOtherServices(project, key, services) {
			continue
		}
		volumeName := vol.Name
		ops = append(ops, limitedDownOp(ctx, limiter, func() error {
			return s.removeVolume(ctx, volumeName, project.Name)
		}))
	}

	return ops
}

// usedByOtherServices tells whether a service outside the given ones uses the volume.
func usedByOtherServices(project *types.Project, volumeKey string, services []string) bool {
	all := make(types.Services, len(project.Services)+len(project.DisabledServices))
	maps.Copy(all, project.DisabledServices)
	maps.Copy(all, project.Services)
	for _, consumer := range volumeConsumers(all, volumeKey) {
		if !slices.Contains(services, consumer) {
			return true
		}
	}
	return false
}

func (s *composeService) ensureImagesDown(ctx context.Context, project *types.Project, options api.DownOptions, limiter *semaphore.Weighted) []downOp {
	pruneOpts := ImagePruneOptions{
		Mode:          options.Images,
		RemoveOrphans: options.RemoveOrphans,
	}

	var ops []downOp
	if pruneOpts.Mode != ImagePruneNone {
		ops = append(ops, func() error {
			return s.removeTaggedImagesOp(ctx, project, pruneOpts, limiter)
		})

		// Apply the same rules to dangling and tagged images: keep images
		// of declared services outside the teardown set and keep orphan
		// images unless RemoveOrphans is set.
		keep := func(img image.Summary) bool {
			return !imageBelongsToKnownService(project, options.RemoveOrphans, img)
		}
		projectName := project.Name
		ops = append(ops, func() error {
			return s.removeDanglingImagesOp(ctx, projectName, keep, limiter)
		})
	}
	return ops
}

// removeTaggedImagesOp computes the project's tagged images to prune and
// removes them, deferring the listing (which itself calls the daemon and
// can fail) to when the op actually runs, for the same reason
// removeDanglingImagesOp does: a listing failure here must not abort
// sibling down ops (network, volumes, dangling images), since — unlike
// this op — they've already been scheduled onto the same errgroup by the
// time `ensureImagesDown` used to fail synchronously.
//
// limiter is shared with the rest of down's ops (see down()'s comment) so
// this op's fan-out doesn't spend its own full maxConcurrency budget on top
// of removeDanglingImagesOp's, which runs concurrently with it.
func (s *composeService) removeTaggedImagesOp(ctx context.Context, project *types.Project, pruneOpts ImagePruneOptions, limiter *semaphore.Weighted) error {
	images, err := NewImagePruner(s.apiClient(), project, limiter).ImagesToPrune(ctx, pruneOpts)
	if err != nil {
		s.events.On(progress.Error("Tagged images", err.Error()))
		return err
	}

	var mu sync.Mutex
	var errs []error
	// concurrency.ForEach's own error handling isn't used here since a single
	// image failure must not cancel the shared errgroup ctx (see
	// TestRemoveTaggedImagesOp_ContinuesAfterOneImageFails) -- every failure
	// is collected instead, so fn itself always returns nil.
	_ = concurrency.ForEach(ctx, limiter, images, func(ctx context.Context, img string) error {
		if err := s.removeResource("Image "+img, func() error {
			_, err := s.apiClient().ImageRemove(ctx, img, client.ImageRemoveOptions{})
			return err
		}); err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}
		return nil
	})
	return errors.Join(errs...)
}

// removeDanglingImagesOp lists a project's dangling images and removes those
// not spared by keep, deferring both the listing and the removal to when the
// op actually runs so a failure here can't abort the rest of `down` (this op
// runs concurrently with the other resource-removal ops, same as any of
// them).
//
// It stays silent when there's nothing to remove, mirroring removeNetwork's
// silent skip. A listing failure surfaces under the "Dangling images" label
// as a plain error rather than the normal Removing/Removed progression,
// since at that point we don't know whether it would have been a no-op or
// a real removal.
//
// A removal failure keeps the "Removed" label only if at least one image
// actually got removed — with the error visible alongside it, not
// replacing it — otherwise it's reported as a plain error. removeImages
// also tolerates images that are already gone or still in use without that
// being an error, so a nil error here doesn't mean every image was actually
// removed either: stillInUse (a real, not-yet-achieved goal) is checked
// separately, the same distinction removeResource already makes per tagged
// image (an already-gone image simply isn't counted in either bucket).
func (s *composeService) removeDanglingImagesOp(ctx context.Context, projectName string, keep func(image.Summary) bool, limiter *semaphore.Weighted) error {
	eventID := "Dangling images"
	eligible, err := s.eligibleDanglingImages(ctx, projectName, keep)
	if err != nil {
		s.events.On(progress.Error(eventID, err.Error()))
		return err
	}
	if len(eligible) == 0 {
		return nil
	}

	s.events.On(progress.Removing(eventID))
	removed, stillInUse, err := s.removeImages(ctx, eligible, limiter)
	var stillInUseNote string
	if len(stillInUse) > 0 {
		stillInUseNote = fmt.Sprintf("%d image(s) still in use", len(stillInUse))
	}
	switch {
	case err != nil:
		details := err.Error()
		if stillInUseNote != "" {
			details = fmt.Sprintf("%s; %s", details, stillInUseNote)
		}
		if len(removed) == 0 {
			s.events.On(progress.Error(eventID, details))
		} else {
			s.events.On(progress.New(eventID, api.Warning, "Removed", details))
		}
	case len(stillInUse) > 0 && len(removed) == 0:
		s.events.On(progress.New(eventID, api.Warning, "Resource is still in use", stillInUseNote))
	case len(stillInUse) > 0:
		s.events.On(progress.New(eventID, api.Warning, "Removed", stillInUseNote))
	case len(removed) == 0:
		// every eligible image was already gone by the time we got to it:
		// we already emitted "Removing", so this needs a terminal event
		// too, not silence — same wording removeResource uses for a
		// not-found tagged image.
		s.events.On(progress.New(eventID, api.Done, "Warning: No resource found to remove"))
	default:
		s.events.On(progress.Removed(eventID))
	}
	return err
}

func (s *composeService) ensureNetworksDown(ctx context.Context, project *types.Project, limiter *semaphore.Weighted) []downOp {
	var ops []downOp
	for key, n := range project.Networks {
		if n.External {
			continue
		}
		// loop capture variable for op closure
		networkKey := key
		idOrName := n.Name
		ops = append(ops, limitedDownOp(ctx, limiter, func() error {
			return s.removeNetwork(ctx, networkKey, project.Name, idOrName)
		}))
	}
	return ops
}

// attachedContainerNames lists the containers keeping a network in use, so the
// "still in use" warning tells the user what to stop or disconnect. Those are
// typically containers outside the project, which down leaves running.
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

func (s *composeService) removeNetwork(ctx context.Context, composeNetworkName string, projectName string, name string) error {
	res, err := s.apiClient().NetworkList(ctx, client.NetworkListOptions{
		Filters: naming.ProjectFilter(projectName).Add("label", networkFilter(composeNetworkName)),
	})
	if err != nil {
		return fmt.Errorf("failed to list networks: %w", err)
	}
	networks := res.Items

	if len(networks) == 0 {
		return nil
	}

	eventName := "Network " + name
	s.events.On(progress.Removing(eventName))

	var found int
	for _, net := range networks {
		if net.Name != name {
			continue
		}
		nwInspect, err := s.apiClient().NetworkInspect(ctx, net.ID, client.NetworkInspectOptions{})
		if errdefs.IsNotFound(err) {
			s.events.On(progress.New(eventName, api.Warning, "No resource found to remove"))
			return nil
		}
		if err != nil {
			return err
		}
		inspectedNetwork := nwInspect.Network
		if len(inspectedNetwork.Containers) > 0 {
			s.events.On(progress.New(eventName, api.Warning, "Resource is still in use", "by "+attachedContainerNames(inspectedNetwork.Containers)))
			found++
			continue
		}

		if _, err := s.apiClient().NetworkRemove(ctx, net.ID, client.NetworkRemoveOptions{}); err != nil {
			if errdefs.IsNotFound(err) {
				continue
			}
			s.events.On(progress.Error(eventName, err.Error()))
			return fmt.Errorf("failed to remove network %s: %w", name, err)
		}
		s.events.On(progress.Removed(eventName))
		found++
	}

	if found == 0 {
		// in practice, it's extremely unlikely for this to ever occur, as it'd
		// mean the network was present when we queried at the start of this
		// method but was then deleted by something else in the interim
		s.events.On(progress.New(eventName, api.Warning, "No resource found to remove"))
		return nil
	}
	return nil
}

func (s *composeService) removeVolume(ctx context.Context, id string, projectName string) error {
	resource := "Volume " + id

	res, err := s.apiClient().VolumeInspect(ctx, id, client.VolumeInspectOptions{})
	if errdefs.IsNotFound(err) {
		// Already gone
		return nil
	}
	if err != nil {
		// without the inspect result its owner can't be checked: keep it
		return fmt.Errorf("failed to inspect volume %s: %w", id, err)
	}
	// A volume declared with an explicit name can belong to another project
	// sharing that name, or have been created outside Compose: up only reuses
	// such a volume (see ownedConfigHash), so down must not remove it either.
	if owner := res.Volume.Labels[api.ProjectLabel]; owner != projectName {
		reason := fmt.Sprintf("Volume belongs to project %q", owner)
		if owner == "" {
			reason = "Volume was not created by Docker Compose"
		}
		s.events.On(progress.New(resource, api.Warning, "Skipped", reason))
		return nil
	}

	return s.removeResource(resource, func() error {
		_, err := s.apiClient().VolumeRemove(ctx, id, client.VolumeRemoveOptions{
			Force: true,
		})
		return err
	})
}

// classifyRemovalError reports whether a resource-removal error is a benign
// "still in use" (Conflict) or "already gone" (NotFound) condition, as
// opposed to a genuine failure that must be surfaced. Shared by
// removeResource (single resource) and removeImages (a batch), so the two
// can't independently drift on what counts as tolerable.
func classifyRemovalError(err error) (stillInUse, alreadyGone bool) {
	return errdefs.IsConflict(err), errdefs.IsNotFound(err)
}

// removeResource emits a "Removing" progress event, calls op, then emits the appropriate
// completion event based on the error: nil→Removed, conflict→still-in-use warning, not-found→gone warning.
func (s *composeService) removeResource(eventID string, op func() error) error {
	s.events.On(progress.New(eventID, api.Working, "Removing"))
	err := op()
	if err == nil {
		s.events.On(progress.New(eventID, api.Done, "Removed"))
		return nil
	}
	stillInUse, alreadyGone := classifyRemovalError(err)
	if stillInUse {
		s.events.On(progress.New(eventID, api.Warning, "Resource is still in use"))
		return nil
	}
	if alreadyGone {
		s.events.On(progress.New(eventID, api.Done, "Warning: No resource found to remove"))
		return nil
	}
	return err
}

// downObservedState is the state of the containers `down` has listed, as the
// plan sees them: those of every service of the project, whatever they are
// (the one-offs of a service included when they were listed), and the ones that
// belong to no service of it, which are removed when the orphans are. The hook
// containers are those the project retained after a failed pre_start hook, of
// any service, the one that left the model included.
func downObservedState(project *types.Project, containers Containers, hookContainers Containers) *observedState {
	state := &observedState{
		ProjectName:    project.Name,
		Containers:     map[string][]observedContainer{},
		Networks:       map[string][]observedNetwork{},
		Volumes:        map[string][]observedVolume{},
		HookContainers: map[string][]observedContainer{},
	}
	for name := range project.Services {
		state.Containers[name] = nil
		for _, ctr := range containers.filter(isService(name)) {
			state.Containers[name] = append(state.Containers[name], toObservedContainer(ctr))
		}
	}
	for _, ctr := range containers.filter(isOrphaned(project)) {
		state.Orphans = append(state.Orphans, toObservedContainer(ctr))
	}
	for _, ctr := range hookContainers {
		service := ctr.Labels[api.ServiceLabel]
		state.HookContainers[service] = append(state.HookContainers[service], toObservedContainer(ctr))
	}
	return state
}

// projectOrFromResources returns the project the command was given, or else the one
// rebuilt from the resources the containers and the engine hold.
func (s *composeService) projectOrFromResources(ctx context.Context, project *types.Project, containers Containers, projectName string) (*types.Project, error) {
	if project != nil {
		return project, nil
	}
	return s.getProjectWithResources(ctx, containers, projectName)
}

func (s *composeService) getProjectWithResources(ctx context.Context, containers Containers, projectName string) (*types.Project, error) {
	containers = containers.filter(isNotOneOff)
	p, err := s.projectFromName(containers, projectName)
	if err != nil && !api.IsNotFoundError(err) {
		return nil, err
	}
	project, err := p.WithServicesTransform(func(name string, service types.ServiceConfig) (types.ServiceConfig, error) {
		for k := range service.DependsOn {
			if dependency, ok := service.DependsOn[k]; ok {
				dependency.Required = false
				service.DependsOn[k] = dependency
			}
		}
		return service, nil
	})
	if err != nil {
		return nil, err
	}

	volumes, err := s.actualVolumes(ctx, projectName)
	if err != nil {
		return nil, err
	}
	project.Volumes = volumes

	networks, err := s.actualNetworks(ctx, projectName)
	if err != nil {
		return nil, err
	}
	project.Networks = networks

	return project, nil
}

// preStartHookContainers lists the pre_start hook containers that were retained
// after a failed hook run. These containers are created without a
// ConfigHashLabel, so getContainers and the normal teardown path never see them;
// without this step they would survive compose down. When services is non-empty
// the listing is scoped to those services; otherwise the whole project is swept.
func (s *composeService) preStartHookContainers(ctx context.Context, projectName string, services []string) (Containers, error) {
	var filters []client.Filters
	if len(services) == 0 {
		f := naming.ProjectFilter(projectName)
		f.Add("label", hookFilter(preStartHookType))
		filters = []client.Filters{f}
	} else {
		for _, service := range services {
			f := naming.ProjectFilter(projectName)
			f.Add("label", naming.ServiceFilter(service))
			f.Add("label", hookFilter(preStartHookType))
			filters = append(filters, f)
		}
	}
	var hooks Containers
	for _, f := range filters {
		res, err := s.apiClient().ContainerList(ctx, client.ContainerListOptions{
			All:     true,
			Filters: f,
		})
		if err != nil {
			// what was listed is still removed: the failure is reported, not
			// the reason to leave those behind
			return hooks, err
		}
		hooks = append(hooks, res.Items...)
	}
	return hooks, nil
}
