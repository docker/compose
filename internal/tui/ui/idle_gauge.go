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

package ui

import (
	"context"
	"sync"
)

// idleGauge lets a test harness tell "the model is idle" from "a command is
// still about to answer" without guessing with sleeps: the stream pumps report
// into it when they are blocked waiting for the outside world, and how much
// they still hold. It is attached to the model's context by the harness only;
// in the program no gauge exists and every method is a no-op.
type idleGauge struct {
	mu      sync.Mutex
	blocked int          // commands parked on a stream that has nothing to say yet
	pumps   []func() int // each pump's backlog: items emitted and not yet taken by a command
}

type idleGaugeKey struct{}

// withIdleGauge returns ctx carrying a fresh gauge.
func withIdleGauge(ctx context.Context) (context.Context, *idleGauge) {
	a := &idleGauge{}
	return context.WithValue(ctx, idleGaugeKey{}, a), a
}

func idleGaugeOf(ctx context.Context) *idleGauge {
	a, _ := ctx.Value(idleGaugeKey{}).(*idleGauge)
	return a
}

// block marks the calling command as parked on a stream; the returned func
// marks it running again and must be called as soon as the wait returns.
func (a *idleGauge) block() func() {
	if a == nil {
		return func() {}
	}
	a.mu.Lock()
	a.blocked++
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		a.blocked--
		a.mu.Unlock()
	}
}

// watch registers a pump's backlog counter.
func (a *idleGauge) watch(backlog func() int) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.pumps = append(a.pumps, backlog)
	a.mu.Unlock()
}

// parked is the number of commands waiting on a quiet stream.
func (a *idleGauge) parked() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.blocked
}

// backlog is the number of stream items no command has taken yet.
func (a *idleGauge) backlog() int {
	a.mu.Lock()
	pumps := append([]func() int(nil), a.pumps...)
	a.mu.Unlock()
	n := 0
	for _, f := range pumps {
		n += f()
	}
	return n
}
