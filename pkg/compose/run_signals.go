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
	"os"
	"sync/atomic"
	"syscall"

	"github.com/moby/moby/client"
)

// runStopGuard keeps a one-off run's container stoppable when the parent
// docker CLI terminates: the parent closing the plugin socket cancels the
// command context, which must not abort signal forwarding or the wait for
// the container's exit. The parent closing is treated as a request to stop
// the container rather than as an abort.
//
// The guard collapses that request with real signal delivery: a
// process-group kill delivers SIGTERM/SIGINT both to the parent (socket
// closes) and to compose (the signal is forwarded), and the container must
// get a single stop signal either way. Whichever of the two arrives first
// does the stopping; the other is dropped. A limitation this accepts: the
// socket only says the parent is terminating, not which signal it got, so a
// SIGINT addressed to the parent reaches the container as SIGTERM.
type runStopGuard struct {
	apiClient   client.ContainerAPIClient
	containerID string

	// termForwarded reports that a SIGTERM/SIGINT already reached the
	// container, making the synthetic one redundant.
	termForwarded atomic.Bool
	// dropNextTerm reports that the synthetic SIGTERM covers the next real
	// SIGTERM/SIGINT, which is then dropped as the same stop request.
	dropNextTerm atomic.Bool
}

func newRunStopGuard(apiClient client.ContainerAPIClient, containerID string) *runStopGuard {
	return &runStopGuard{apiClient: apiClient, containerID: containerID}
}

// filterSignals copies raw to out until ctx is done or raw closes. A real
// termination signal marks the container as stopping; when the guard's
// synthetic SIGTERM already covered it, it is dropped so the container gets
// the stop request once.
func (g *runStopGuard) filterSignals(ctx context.Context, raw <-chan os.Signal, out chan<- os.Signal) {
	defer close(out)
	for {
		var s os.Signal
		select {
		case sig, ok := <-raw:
			if !ok {
				return
			}
			s = sig
		case <-ctx.Done():
			return
		}
		if s == syscall.SIGTERM || s == syscall.SIGINT {
			g.termForwarded.Store(true)
			if g.dropNextTerm.CompareAndSwap(true, false) {
				continue
			}
		}
		select {
		case out <- s:
		case <-ctx.Done():
			return
		}
	}
}

// onParentDeath applies the parent termination as a stop request: a SIGTERM
// goes to the container unless a termination signal was already forwarded.
// It reports whether the synthetic signal was sent.
func (g *runStopGuard) onParentDeath(ctx context.Context) (bool, error) {
	if g.termForwarded.Load() {
		return false, nil
	}
	g.dropNextTerm.Store(true)
	_, err := g.apiClient.ContainerKill(ctx, g.containerID, client.ContainerKillOptions{Signal: "SIGTERM"})
	if err != nil {
		// the container never got the signal, so there is nothing for a
		// later real signal to duplicate
		g.dropNextTerm.Store(false)
		return false, err
	}
	g.termForwarded.Store(true)
	return true, nil
}
