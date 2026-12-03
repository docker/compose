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
	"fmt"
	"strings"

	"github.com/moby/moby/client"

	"github.com/docker/compose/v5/internal/concurrency"
	"github.com/docker/compose/v5/internal/naming"
	"github.com/docker/compose/v5/internal/progress"
	"github.com/docker/compose/v5/pkg/api"
)

func (s *composeService) Remove(ctx context.Context, projectName string, options api.RemoveOptions) error {
	projectName = strings.ToLower(projectName)

	if options.Stop {
		// Stop's own "stop" Start/Done cycle runs sequentially, fully
		// closed, before "remove"'s below — ttyWriter supports that.
		err := s.Stop(ctx, projectName, api.StopOptions{
			Services: options.Services,
			Project:  options.Project,
		})
		if err != nil {
			return err
		}
	}

	containers, err := s.getContainers(ctx, projectName, oneOffExclude, true, options.Services...)
	if err != nil {
		if api.IsNotFoundError(err) {
			_, _ = fmt.Fprintln(s.stderr(), "No stopped containers")
			return nil
		}
		return err
	}

	if options.Project != nil {
		containers = containers.filter(isService(options.Project.ServiceNames()...))
	}

	var stoppedContainers Containers
	for _, ctr := range containers {
		// We have to inspect containers, as State reported by getContainers suffers a race condition
		inspected, err := s.apiClient().ContainerInspect(ctx, ctr.ID, client.ContainerInspectOptions{})
		if api.IsNotFoundError(err) {
			// Already removed. Maybe configured with auto-remove
			continue
		}
		if err != nil {
			return err
		}
		if !inspected.Container.State.Running || (options.Stop && s.dryRun) {
			stoppedContainers = append(stoppedContainers, ctr)
		}
	}

	var names []string
	for _, ctr := range stoppedContainers {
		names = append(names, naming.CanonicalContainerName(ctr))
	}

	if len(names) == 0 {
		return api.ErrNoResources
	}

	msg := "Going to remove " + strings.Join(names, ", ")
	if options.Force {
		_, _ = fmt.Fprintln(s.stdout(), msg)
	} else {
		confirm, err := s.prompt(ctx, msg, false)
		if err != nil {
			return err
		}
		if !confirm {
			return nil
		}
	}
	return Run(ctx, func(ctx context.Context) error {
		return s.remove(ctx, stoppedContainers, options)
	}, "remove", s.events)
}

func (s *composeService) remove(ctx context.Context, containers Containers, options api.RemoveOptions) error {
	eg, ctx := concurrency.NewErrgroup(ctx, s.maxConcurrency)
	for _, ctr := range containers {
		eg.Go(func() error {
			eventName := getContainerProgressName(ctr)
			s.events.On(progress.Removing(eventName))
			_, err := s.apiClient().ContainerRemove(ctx, ctr.ID, client.ContainerRemoveOptions{
				RemoveVolumes: options.Volumes,
				Force:         options.Force,
			})
			if err == nil {
				s.events.On(progress.Removed(eventName))
			}
			return err
		})
	}
	return eg.Wait()
}
