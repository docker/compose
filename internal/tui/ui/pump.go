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
	"fmt"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
)

// batchWindow bounds how often a stream wakes the UI: items arriving within
// the window are delivered as one message (at most ~30 frames/s).
const (
	batchWindow = 33 * time.Millisecond
	batchMax    = 2000
	pumpBuffer  = 4096
)

// pump turns a blocking producer (an SDK call that reports through a
// callback) into batched messages.
type pump[T any] struct {
	ch    chan T
	done  chan struct{}
	crash string // set (before done is closed) when the producer panicked

	waiting atomic.Int32 // commands parked on the first item of this pump (the idle gauge reads it)
}

// startPump runs produce in its own goroutine. The goroutine ends when
// produce returns; produce must return when ctx is cancelled.
func startPump[T any](ctx context.Context, produce func(ctx context.Context, emit func(T))) *pump[T] {
	p := &pump[T]{ch: make(chan T, pumpBuffer), done: make(chan struct{})}
	// items nobody is about to take (no command waits on this pump) are not pending work
	idleGaugeOf(ctx).watch(func() int {
		if p.waiting.Load() == 0 {
			return 0
		}
		return len(p.ch)
	})
	go func() {
		defer close(p.done)
		// a panic in an SDK callback or in the producer must not take the
		// terminal down with it: it ends this stream and says so
		defer func() {
			if r := recover(); r != nil {
				p.crash = fmt.Sprint(r)
			}
		}()
		produce(ctx, func(v T) {
			select {
			case p.ch <- v:
			case <-ctx.Done():
			}
		})
	}()
	return p
}

// batch is what a pump delivers.
type batch[T any] struct {
	items []T
	done  bool   // the producer ended and every item was delivered
	crash string // why, when it ended by panicking
}

// wait is the tea.Cmd that delivers the next batch, wrapped in a message by wrap.
func (p *pump[T]) wait(ctx context.Context, wrap func(batch[T]) tea.Msg) tea.Cmd {
	return func() tea.Msg {
		var items []T
		unblock := idleGaugeOf(ctx).block()
		p.waiting.Add(1)
		select {
		case v := <-p.ch:
			p.waiting.Add(-1)
			unblock()
			items = append(items, v)
		case <-p.done:
			p.waiting.Add(-1)
			unblock()
			// drain what is left
			for {
				select {
				case v := <-p.ch:
					items = append(items, v)
				default:
					return wrap(batch[T]{items: items, done: true, crash: p.crash})
				}
			}
		case <-ctx.Done():
			p.waiting.Add(-1)
			unblock()
			return wrap(batch[T]{done: true})
		}
		timer := time.NewTimer(batchWindow)
		defer timer.Stop()
		for len(items) < batchMax {
			select {
			case v := <-p.ch:
				items = append(items, v)
			case <-timer.C:
				return wrap(batch[T]{items: items})
			case <-ctx.Done():
				return wrap(batch[T]{items: items, done: true})
			}
		}
		return wrap(batch[T]{items: items})
	}
}
