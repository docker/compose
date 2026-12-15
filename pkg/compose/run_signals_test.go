/*
   Copyright 2026 Docker Compose CLI authors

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
	"os"
	"syscall"
	"testing"

	"github.com/moby/moby/client"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/pkg/mocks"
)

// TestRunStopGuardSignalBeforeParentDeath pins the ordering where the real
// signal wins: the forwarded SIGTERM does the stopping, and the parent
// closing the plugin socket right after adds no second signal.
func TestRunStopGuardSignalBeforeParentDeath(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	// no ContainerKill expectation: any synthetic signal fails the test
	guard := newRunStopGuard(mocks.NewMockAPIClient(mockCtrl), "c1")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	raw, out := make(chan os.Signal, 1), make(chan os.Signal, 1)
	go guard.filterSignals(ctx, raw, out)

	raw <- syscall.SIGTERM
	assert.Equal(t, <-out, syscall.SIGTERM)

	sent, err := guard.onParentDeath(ctx)
	assert.NilError(t, err)
	assert.Equal(t, sent, false)
}

// TestRunStopGuardParentDeathBeforeSignal pins the ordering where the parent
// closing wins: the guard sends the synthetic SIGTERM, the real signal of the
// same process-group kill is dropped as the same stop request, and signals
// arriving after that still reach the container.
func TestRunStopGuardParentDeathBeforeSignal(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	apiClient := mocks.NewMockAPIClient(mockCtrl)

	killed := make(chan struct{}, 1)
	apiClient.EXPECT().ContainerKill(gomock.Any(), "c1", client.ContainerKillOptions{Signal: "SIGTERM"}).
		Times(1).
		DoAndReturn(func(context.Context, string, client.ContainerKillOptions) (client.ContainerKillResult, error) {
			killed <- struct{}{}
			return client.ContainerKillResult{}, nil
		})
	guard := newRunStopGuard(apiClient, "c1")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	raw, out := make(chan os.Signal, 2), make(chan os.Signal, 2)
	go guard.filterSignals(ctx, raw, out)

	sent, err := guard.onParentDeath(ctx)
	assert.NilError(t, err)
	assert.Equal(t, sent, true)
	<-killed

	// the real SIGTERM of the process-group kill is the same request: it is
	// dropped. The filter handles signals in order, so the SIGQUIT coming out
	// proves the drop was processed.
	raw <- syscall.SIGTERM
	raw <- syscall.SIGQUIT
	assert.Equal(t, <-out, syscall.SIGQUIT)

	// a later termination signal still reaches the container
	raw <- syscall.SIGINT
	assert.Equal(t, <-out, syscall.SIGINT)
}

// TestRunStopGuardFailedSyntheticKill pins that a real termination signal is
// not dropped when the synthetic SIGTERM never reached the container.
func TestRunStopGuardFailedSyntheticKill(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	apiClient := mocks.NewMockAPIClient(mockCtrl)

	apiClient.EXPECT().ContainerKill(gomock.Any(), "c1", gomock.Any()).
		Times(1).
		Return(client.ContainerKillResult{}, errors.New("no such container"))
	guard := newRunStopGuard(apiClient, "c1")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	raw, out := make(chan os.Signal, 1), make(chan os.Signal, 1)
	go guard.filterSignals(ctx, raw, out)

	sent, err := guard.onParentDeath(ctx)
	assert.Error(t, err, "no such container")
	assert.Equal(t, sent, false)

	raw <- syscall.SIGTERM
	assert.Equal(t, <-out, syscall.SIGTERM)
}
