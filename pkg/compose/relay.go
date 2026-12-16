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

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	relaymgr "github.com/docker/compose/v5/internal/relay" // not "relay": a test type of this package already goes by that name
	"github.com/docker/compose/v5/pkg/api"
)

// The relay containers and relay link networks standing in for provider
// services are managed in internal/relay (and deployed by internal/provider):
// composeService hands that package the engine it works with, and the
// functions below let the lifecycle code keep calling it by the names it
// always did.

func (s *composeService) relayService() *relaymgr.Service {
	return relaymgr.New(relayBackend{s})
}

func isRelayContainer(ctr container.Summary) bool {
	return relaymgr.IsContainer(ctr)
}

// relayBackend is the engine of a composeService, as internal/relay sees it.
type relayBackend struct {
	s *composeService
}

func (b relayBackend) ContainerAPI() client.ContainerAPIClient {
	return b.s.apiClient()
}

func (b relayBackend) ImageAPI() client.ImageAPIClient {
	return b.s.apiClient()
}

func (b relayBackend) NetworkAPI() client.NetworkAPIClient {
	return b.s.apiClient()
}

func (b relayBackend) Events() api.EventProcessor {
	return b.s.events
}

func (b relayBackend) IsDesktopIntegrationActive(ctx context.Context) (bool, error) {
	return b.s.isDesktopIntegrationActive(ctx)
}
