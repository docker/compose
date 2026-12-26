//go:build !windows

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
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/moby/moby/api/types/events"
	"gotest.tools/v3/assert"
)

// TestUpInteractiveDoesNotHandleSignalsDuringTheCreatePhase pins when an
// interactive up starts to handle SIGINT and SIGTERM itself: once its Create
// phase is over, not before. A signal met during the Create phase belongs to
// its caller, which interrupts the phase through the context; were the
// session already registered, the signal would be waiting in its channel when
// it starts and tear the application down at once, a graceful stop nobody
// asked for after the interruption had been dealt with.
//
// The signal is real: the test takes it too, so that it doesn't end the test
// process, and waits for it to be delivered.
func TestUpInteractiveDoesNotHandleSignalsDuringTheCreatePhase(t *testing.T) {
	mine := make(chan os.Signal, 1)
	signal.Notify(mine, syscall.SIGINT)
	defer signal.Stop(mine)

	h := newInteractiveUpHarness(t)
	// the callback runs in the goroutine of the up, which may outlive the test
	// when the up does not return in time: it reports through a channel the test
	// reads, not through t
	onCreateErr := make(chan error, 1)
	h.daemon.onCreate = func() {
		if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
			onCreateErr <- err
			return
		}
		select {
		case <-mine:
		case <-t.Context().Done():
			onCreateErr <- errors.New("the signal was never delivered")
		}
	}

	assert.NilError(t, h.up(t))
	select {
	case err := <-onCreateErr:
		t.Error(err)
	default:
	}
	assert.Equal(t, h.daemon.indexOf("stop"), -1, "the application was stopped after a signal met during the Create phase: %v", h.daemon.recorded())
}

// interruptions tells whether an interruption also cancels the caller's context,
// as the CLI does (see AdaptCmd) unless the navigation menu took the Ctrl+C.
var interruptions = map[string]bool{"signal": false, "signal and canceled context": true}

// TestUpInteractiveStopsAContainerThatStartsAfterTheTeardownSweep pins what a
// graceful teardown does with a container whose start was already in flight
// when it stopped the application: the one-shot sweep of the teardown misses
// it, since it was not up yet, and it comes up right after. The session stops
// it as it appears, rather than staying up for as long as it runs.
//
// The interruption is a real signal, the one the session itself handles: the
// test takes it too, so that it doesn't end the test process.
func TestUpInteractiveStopsAContainerThatStartsAfterTheTeardownSweep(t *testing.T) {
	for name, cancels := range interruptions {
		t.Run(name, func(t *testing.T) {
			mine := make(chan os.Signal, 1)
			signal.Notify(mine, syscall.SIGINT)
			defer signal.Stop(mine)

			h := newInteractiveUpHarness(t)
			h.daemon.startGate = make(chan struct{})
			h.daemon.neverExits = true
			h.daemon.stopEndsStartedContainer = true
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// the goroutine may outlive the test: it reports through a channel the
			// test reads, not through t
			killErr := make(chan error, 1)
			go func() {
				select {
				case <-h.daemon.callSignal("start-requested"):
				case <-t.Context().Done():
					return
				}
				if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
					killErr <- err
					return
				}
				if cancels {
					cancel()
				}
				// the sweep of the teardown, which finds the container not up yet
				select {
				case <-h.daemon.callSignal("stop"):
				case <-t.Context().Done():
					return
				}
				// the start goes through right after it
				close(h.daemon.startGate)
			}()

			assert.NilError(t, h.upWith(t, ctx, cancel))
			assert.Equal(t, callsOf(h.daemon, "stop"), 2, "the container that started after the sweep must be stopped too: %v", h.daemon.recorded())
			select {
			case err := <-killErr:
				t.Error(err)
			default:
			}
		})
	}
}

func TestUpInteractiveSecondInterruptionKills(t *testing.T) {
	for name, cancels := range interruptions {
		t.Run(name, func(t *testing.T) {
			mine := make(chan os.Signal, 2)
			signal.Notify(mine, syscall.SIGINT)
			defer signal.Stop(mine)

			h := newInteractiveUpHarness(t)
			h.daemon.neverExits = true
			h.daemon.stopEndsContainer = true
			h.daemon.stopGate = make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			killErr := make(chan error, 1)
			go func() {
				select {
				case <-h.daemon.callSignal("start"):
				case <-t.Context().Done():
					return
				}
				if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
					killErr <- err
					return
				}
				if cancels {
					cancel()
				}
				select {
				case <-h.daemon.callSignal("stop"):
				case <-t.Context().Done():
					return
				}
				if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
					killErr <- err
					return
				}
				select {
				case <-h.daemon.callSignal("kill"):
				case <-time.After(2 * time.Second):
					close(h.daemon.stopGate)
				case <-t.Context().Done():
				}
			}()

			assert.NilError(t, h.upWith(t, ctx, cancel))
			assert.Equal(t, callsOf(h.daemon, "kill"), 1, "the second interruption must kill the container: %v", h.daemon.recorded())
			select {
			case err := <-killErr:
				t.Error(err)
			default:
			}
		})
	}
}

// TestUpInteractiveSecondInterruptionKillsALateStarterSlowToStop: the stop of a
// late starter outlasts the drain window of an interrupted session.
func TestUpInteractiveSecondInterruptionKillsALateStarterSlowToStop(t *testing.T) {
	for name, cancels := range interruptions {
		t.Run(name, func(t *testing.T) {
			mine := make(chan os.Signal, 2)
			signal.Notify(mine, syscall.SIGINT)
			defer signal.Stop(mine)

			h := newInteractiveUpHarness(t)
			h.svc.logStreamDrainTimeout = 100 * time.Millisecond
			h.daemon.startGate = make(chan struct{})
			h.daemon.neverExits = true
			h.daemon.stopEndsStartedContainer = true
			h.daemon.stopGate = make(chan struct{})
			h.daemon.gatesStartedOnly = true
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			killErr := make(chan error, 1)
			go func() {
				if err := interruptTwiceAroundASlowLateStop(t, h, cancels, cancel); err != nil {
					killErr <- err
				}
			}()

			assert.NilError(t, h.upWith(t, ctx, cancel))
			assert.Equal(t, callsOf(h.daemon, "kill"), 1, "the second interruption must kill the late starter: %v", h.daemon.recorded())
			select {
			case err := <-killErr:
				t.Error(err)
			default:
			}
		})
	}
}

// interruptTwiceAroundASlowLateStop may outlive the test: it reports through its
// error, not through t.
func interruptTwiceAroundASlowLateStop(t *testing.T, h *interactiveUpHarness, cancels bool, cancel context.CancelFunc) error {
	reached := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		case <-t.Context().Done():
			return false
		}
	}
	if !reached(h.daemon.callSignal("start-requested")) {
		return nil
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		return err
	}
	if cancels {
		cancel()
	}
	// the sweep finds the container not started yet
	if !reached(h.daemon.callSignal("stop")) {
		return nil
	}
	close(h.daemon.startGate)
	if !reached(h.daemon.callSignal("stop-held")) {
		return nil
	}
	select {
	case <-time.After(5 * h.svc.logStreamDrainTimeout):
	case <-t.Context().Done():
		return nil
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		return err
	}
	select {
	case <-h.daemon.callSignal("kill"):
	case <-time.After(2 * time.Second):
		close(h.daemon.stopGate)
	case <-t.Context().Done():
	}
	return nil
}

// TestUpInteractiveOneInterruptionDoesNotKill pins that the canceled context and
// the signal of a single Ctrl+C count as one interruption.
func TestUpInteractiveOneInterruptionDoesNotKill(t *testing.T) {
	mine := make(chan os.Signal, 1)
	signal.Notify(mine, syscall.SIGINT)
	defer signal.Stop(mine)

	h := newInteractiveUpHarness(t)
	h.daemon.neverExits = true
	h.daemon.stopEndsContainer = true
	h.daemon.stopGate = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	killErr := make(chan error, 1)
	go func() {
		select {
		case <-h.daemon.callSignal("start"):
		case <-t.Context().Done():
			return
		}
		cancel()
		select {
		case <-h.daemon.callSignal("stop"):
		case <-t.Context().Done():
			return
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
			killErr <- err
			return
		}
		select {
		case <-h.daemon.callSignal("kill"):
		case <-time.After(300 * time.Millisecond):
			close(h.daemon.stopGate)
		case <-t.Context().Done():
		}
	}()

	assert.NilError(t, h.upWith(t, ctx, cancel))
	assert.Equal(t, callsOf(h.daemon, "kill"), 0, "a single interruption must leave the container its grace period: %v", h.daemon.recorded())
	select {
	case err := <-killErr:
		t.Error(err)
	default:
	}
}

// TestUpInteractiveInterruptedEndsDespiteAContainerItDoesNotStop models an orphan
// the monitor follows by a container whose stop emits no die event.
func TestUpInteractiveInterruptedEndsDespiteAContainerItDoesNotStop(t *testing.T) {
	h := newInteractiveUpHarness(t)
	h.svc.logStreamDrainTimeout = 50 * time.Millisecond
	h.daemon.neverExits = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-h.daemon.callSignal("start"):
			cancel()
		case <-t.Context().Done():
		}
	}()

	assert.NilError(t, h.upWith(t, ctx, cancel))
	assert.Assert(t, h.daemon.indexOf("stop") >= 0, "the interruption must stop the application: %v", h.daemon.recorded())
}

// TestUpInteractiveIgnoresTheStartPhaseErrorOfAnInterruptedUp pins that a
// Start phase failing while the up is being torn down is not the up's error:
// the Start phase runs on a context that outlives the interruption, so the
// graceful stop the interruption triggers can land on a container whose start
// is still in flight, and the start then fails because of it.
//
// The interruption is a real signal (see
// TestUpInteractiveStopsAContainerThatStartsAfterTheTeardownSweep).
func TestUpInteractiveIgnoresTheStartPhaseErrorOfAnInterruptedUp(t *testing.T) {
	mine := make(chan os.Signal, 1)
	signal.Notify(mine, syscall.SIGINT)
	defer signal.Stop(mine)

	h := newInteractiveUpHarness(t)
	h.daemon.startGate = make(chan struct{})
	h.daemon.startErr = errors.New("container start interrupted by the stop")
	h.daemon.stopEndsContainer = true
	killErr := make(chan error, 1)
	go func() {
		// the container start is in flight when the interruption comes, and
		// fails only once the graceful stop it triggered went through
		select {
		case <-h.daemon.callSignal("start-requested"):
		case <-t.Context().Done():
			return
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
			killErr <- err
			return
		}
		select {
		case <-h.daemon.callSignal("stop"):
		case <-t.Context().Done():
			return
		}
		close(h.daemon.startGate)
	}()

	assert.NilError(t, h.up(t))
	select {
	case err := <-killErr:
		t.Error(err)
	default:
	}
}

// TestUpInteractiveStopsWaitingForAContainerTheStartPhaseNeverStarted pins that
// an up torn down while its Start phase gives up on a container still in the
// created state returns, instead of waiting for it for good: stopping a
// container that never started emits no die event, so the monitor, which
// follows every created container, would never see it end. The Start phase
// fails once the stop the interruption triggered went through, the container
// still not started.
//
// The interruption is a real signal (see
// TestUpInteractiveStopsAContainerThatStartsAfterTheTeardownSweep).
func TestUpInteractiveStopsWaitingForAContainerTheStartPhaseNeverStarted(t *testing.T) {
	mine := make(chan os.Signal, 1)
	signal.Notify(mine, syscall.SIGINT)
	defer signal.Stop(mine)

	h := newInteractiveUpHarness(t)
	h.daemon.startGate = make(chan struct{})
	h.daemon.startErr = errors.New("container start interrupted by the stop")
	killErr := make(chan error, 1)
	go func() {
		select {
		case <-h.daemon.callSignal("start-requested"):
		case <-t.Context().Done():
			return
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
			killErr <- err
			return
		}
		// the stop finds a container that never started: no die event follows
		select {
		case <-h.daemon.callSignal("stop"):
		case <-t.Context().Done():
			return
		}
		close(h.daemon.startGate)
	}()

	assert.NilError(t, h.up(t))
	assert.Equal(t, h.daemon.indexOf("start"), -1, "the container must never have started: %v", h.daemon.recorded())
	select {
	case err := <-killErr:
		t.Error(err)
	default:
	}
}

// TestUpInteractiveInterruptedWhileTheStartPhaseOutlivesTheMonitor pins that an
// interruption met while the Start phase is still running stops the application
// even though the monitor already ended: every attached container is gone (here
// it died before its start went through) while the Start phase is blocked (on a
// dependency wait of an unattached service in a real project, on the start gate
// here). The monitor ending must not end the event loop with it, which is the
// one handling the interruption: nothing would, and the up would hang on the
// Start phase with Ctrl+C swallowed.
//
// The interruption is a real signal (see
// TestUpInteractiveStopsAContainerThatStartsAfterTheTeardownSweep).
func TestUpInteractiveInterruptedWhileTheStartPhaseOutlivesTheMonitor(t *testing.T) {
	for name, wait := range map[string]bool{"up": false, "up --wait": true} {
		t.Run(name, func(t *testing.T) {
			mine := make(chan os.Signal, 1)
			signal.Notify(mine, syscall.SIGINT)
			defer signal.Stop(mine)

			h := newInteractiveUpHarness(t)
			h.daemon.startGate = make(chan struct{})
			killErr := make(chan error, 1)
			go func() {
				select {
				case <-h.daemon.callSignal("start-requested"):
				case <-t.Context().Done():
					return
				}
				// the attached container is gone: the monitor ends
				h.daemon.eventLog.emit(containerMessage(events.ActionDie, "c1", "test-web-1", "web", map[string]string{"exitCode": "0"}))
				time.Sleep(3 * containerExitDelay)
				if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
					killErr <- err
					return
				}
				// the Start phase stays blocked until the application is stopped
				select {
				case <-h.daemon.callSignal("stop"):
				case <-time.After(3 * time.Second):
				case <-t.Context().Done():
					return
				}
				close(h.daemon.startGate)
			}()
			options := interactiveUpOptions()
			options.Start.Wait = wait
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			_ = h.upWithOptions(t, ctx, cancel, options)

			assert.Assert(t, callsOf(h.daemon, "stop") >= 1, "the interruption must stop the application while the Start phase is blocked: %v", h.daemon.recorded())
			select {
			case err := <-killErr:
				t.Error(err)
			default:
			}
		})
	}
}
