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

	"github.com/docker/compose/v5/pkg/api"
)

func (s *composeService) Stop(ctx context.Context, projectName string, options api.StopOptions) error {
	return Run(ctx, func(ctx context.Context) error {
		return s.stop(ctx, strings.ToLower(projectName), options, nil)
	}, "stop", s.events)
}

// stop builds and executes a Stop-only plan: the containers of the targeted
// services, none of their dependents, in reverse dependency order (see
// planStopPhase). It never converges anything. The listener, when there is one,
// receives the logs of the pre_stop hooks.
func (s *composeService) stop(ctx context.Context, projectName string, options api.StopOptions, listener api.ContainerEventListener) error {
	project := options.Project
	if project == nil {
		containers, err := s.getContainers(ctx, projectName, oneOffExclude, true)
		if err != nil {
			return err
		}
		project, err = s.getProjectWithResources(ctx, containers, projectName)
		if err != nil {
			return err
		}
	}

	observed, err := s.collectObservedState(ctx, project, ScopeStop)
	if err != nil {
		return err
	}

	plan, err := reconcile(ctx, project, observed, ReconcileOptions{
		Scope:    ScopeStop,
		Services: options.Services,
		Timeout:  options.Timeout,
	}, s.prompt)
	if err != nil {
		return err
	}
	exec := s.newPlanExecutor(project, observed)
	exec.listener = listener
	return exec.run(ctx, plan)
}
