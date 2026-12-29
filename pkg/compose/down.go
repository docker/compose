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
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"github.com/sirupsen/logrus"
	"golang.org/x/sync/semaphore"

	"github.com/docker/compose/v5/internal/concurrency"
	"github.com/docker/compose/v5/internal/depgraph"
	"github.com/docker/compose/v5/internal/naming"
	"github.com/docker/compose/v5/internal/progress"
	"github.com/docker/compose/v5/pkg/api"
)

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

	// the services a scoped down tears down: the ones asked for and those that
	// depend on them, whose volumes are therefore not kept for them
	var tornDown []string
	if len(options.Services) > 0 {
		graph, err := depgraph.NewGraph(project, depgraph.ServiceStarted)
		if err != nil {
			return err
		}
		tornDown = graph.WithDependents(options.Services)
		if options.Volumes && options.Project == nil {
			keepMountedVolumes(project.Volumes, containers.filter(isNotOneOff, isService(tornDown...)))
		}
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
	listingErrs := s.observeResourcesToRemove(ctx, project, imageProject, tornDown, options, observed)
	if hookErr != nil {
		listingErrs = append(listingErrs, hookErr)
	}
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
	// a resource that could not be listed may well exist: its error is returned,
	// and nothing must claim there was nothing to remove
	resourceToRemove = resourceToRemove || !plan.IsEmpty() || len(listingErrs) > 0
	if err := s.newPlanExecutor(project, observed).run(ctx, plan); err != nil {
		return errors.Join(append([]error{err}, listingErrs...)...)
	}

	if !resourceToRemove {
		logrus.Warnf("Warning: No resource found to remove for project %q.", projectName)
	}
	return errors.Join(listingErrs...)
}

// observeResourcesToRemove lists the resources `down` removes once its containers
// are gone: the networks, the jobs, and the images and volumes it is asked for.
// What cannot be listed is not removed, and its error is returned for the end of
// the teardown: the resources of a project are removed independently of one
// another. tornDown are the services a scoped down tears down.
func (s *composeService) observeResourcesToRemove(ctx context.Context, project, imageProject *types.Project, tornDown []string, options api.DownOptions, observed *observedState) []error {
	var errs []error
	// unlike a network, which stays while a container still uses it, nothing
	// keeps a job that a partial down must leave alone
	if len(options.Services) == 0 {
		s.observeJobs(ctx, project, observed)
	}
	if err := s.observeNetworks(ctx, project.Name, observed); err != nil {
		errs = append(errs, fmt.Errorf("failed to list networks: %w", err))
	}
	if err := s.observeLinkNetworks(ctx, project.Name, observed); err != nil {
		errs = append(errs, err)
	}
	if imageProject != nil {
		errs = append(errs, s.observeImages(ctx, imageProject, options, observed)...)
	}
	if options.Volumes {
		errs = append(errs, s.observeVolumes(ctx, project, len(options.Services) > 0, tornDown, observed)...)
	}
	return errs
}

// observeVolumes records in state.Volumes the named volumes `down --volumes`
// removes, with the project each belongs to by its label: the ones the project
// declares and the engine has. A scoped down, run with services given, keeps a
// volume that a service other than the ones it tore down uses: the engine
// refuses to remove it only while a container holds it. scoped is explicit
// rather than inferred from services, so that a scoped down with no service torn
// down keeps every volume in use instead of removing them all. A volume that
// cannot be inspected is not removed, as its owner cannot be checked, and says
// why.
func (s *composeService) observeVolumes(ctx context.Context, project *types.Project, scoped bool, services []string, state *observedState) []error {
	var mu sync.Mutex
	var errs []error
	var keys []string
	for key, vol := range project.Volumes {
		if bool(vol.External) || (scoped && usedByOtherServices(project, key, services)) {
			continue
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	_ = concurrency.ForEach(ctx, concurrency.NewLimiter(s.maxConcurrency), keys, func(ctx context.Context, key string) error {
		name := project.Volumes[key].Name
		res, err := s.apiClient().VolumeInspect(ctx, name, client.VolumeInspectOptions{})
		mu.Lock()
		defer mu.Unlock()
		switch {
		case errdefs.IsNotFound(err):
			// already gone
		case err != nil:
			errs = append(errs, fmt.Errorf("failed to inspect volume %s: %w", name, err))
		default:
			state.Volumes[key] = append(state.Volumes[key], observedVolume{Name: name, ProjectName: res.Volume.Labels[api.ProjectLabel]})
		}
		return nil
	})
	return errs
}

// keepMountedVolumes narrows the project rebuilt from labels to the volumes
// mounted by the containers being torn down. The project label alone also
// matches volumes left behind by services whose containers are already gone.
func keepMountedVolumes(volumes types.Volumes, containers Containers) {
	mounted := map[string]bool{}
	for _, ctr := range containers {
		for _, m := range ctr.Mounts {
			if m.Type == mount.TypeVolume {
				mounted[m.Name] = true
			}
		}
	}
	maps.DeleteFunc(volumes, func(_ string, v types.VolumeConfig) bool {
		return !mounted[v.Name]
	})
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

// observeImages lists the images `down --rmi` removes, the tagged ones of the
// project and its dangling ones, with the same rules for both: images of declared
// services outside the teardown set are kept, and so are orphan images unless
// RemoveOrphans is set. A listing that fails is reported under the row of the
// images it was for, and the other one is listed all the same.
func (s *composeService) observeImages(ctx context.Context, project *types.Project, options api.DownOptions, state *observedState) []error {
	var errs []error
	limiter := concurrency.NewLimiter(s.maxConcurrency)

	tagged, err := NewImagePruner(s.apiClient(), project, limiter).ImagesToPrune(ctx, ImagePruneOptions{
		Mode:          options.Images,
		RemoveOrphans: options.RemoveOrphans,
	})
	if err != nil {
		s.events.On(progress.Error("Tagged images", err.Error()))
		errs = append(errs, err)
	}
	state.TaggedImages = tagged

	keep := func(img image.Summary) bool {
		return !imageBelongsToKnownService(project, options.RemoveOrphans, img)
	}
	dangling, err := s.eligibleDanglingImages(ctx, project.Name, keep)
	if err != nil {
		s.events.On(progress.Error("Dangling images", err.Error()))
		errs = append(errs, err)
	}
	for _, img := range dangling {
		state.DanglingImages = append(state.DanglingImages, img.ID)
	}
	return errs
}

// removeProjectDanglingImages removes the dangling images of a project, and
// tells about them as one row, whatever their number: an image ID means nothing
// to the user.
//
// A removal failure keeps the "Removed" label only if at least one image
// actually got removed — with the error visible alongside it, not
// replacing it — otherwise it's reported as a plain error. removeImages
// also tolerates images that are already gone or still in use without that
// being an error, so a nil error here doesn't mean every image was actually
// removed either: stillInUse (a real, not-yet-achieved goal) is checked
// separately, the same distinction keepRemovalOutcome already makes per tagged
// image (an already-gone image simply isn't counted in either bucket).
func (s *composeService) removeProjectDanglingImages(ctx context.Context, eventID string, ids []string, limiter *semaphore.Weighted) error {
	eligible := make([]image.Summary, len(ids))
	for i, id := range ids {
		eligible[i] = image.Summary{ID: id}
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
		// too, not silence — same wording keepRemovalOutcome uses for a
		// not-found tagged image.
		s.events.On(progress.New(eventID, api.Done, "Warning: No resource found to remove"))
	default:
		s.events.On(progress.Removed(eventID))
	}
	return err
}

// classifyRemovalError reports whether a resource-removal error is a benign
// "still in use" (Conflict) or "already gone" (NotFound) condition, as
// opposed to a genuine failure that must be surfaced. Shared by the removal of a
// single resource (keepRemovalOutcome) and removeImages (a batch), so the two
// can't independently drift on what counts as tolerable.
func classifyRemovalError(err error) (stillInUse, alreadyGone bool) {
	return errdefs.IsConflict(err), errdefs.IsNotFound(err)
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
