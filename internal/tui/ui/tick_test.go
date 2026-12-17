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
	"testing"
	"time"

	"gotest.tools/v3/assert"
)

// The tick only needs to be fast while something spins: an idle screen is
// redrawn once a second, which is all the clock and the durations need.
func TestTheTickIsSlowUnlessSomethingSpins(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
	h.advance(time.Second)
	h.advance(time.Second)
	_ = h.m.View()
	assert.Equal(t, h.m.tickDelay(), tickIdle)
	h.m.proj.loading, h.m.proj.rows = true, nil // "Loading projects… ⣾"
	_ = h.m.View()
	assert.Equal(t, h.m.tickDelay(), tickBusy)
}

// An input that lands while the next tick is a slow one restarts the chain
// fast, so that the spinner of the action it starts does not wait a second to
// turn; the tick of the old chain is dropped when it arrives. A reply from the
// engine leaves the chain alone.
func TestAnInputDuringASlowTickRestartsItFast(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true, ticks: true})
	mm, _ := h.m.Update(tickMsg{gen: h.m.tickGen}) // nothing spins: the next tick is a slow one
	h.m = mm.(Model)
	assert.Assert(t, h.m.tickSlow)
	gen := h.m.tickGen
	mm, _ = h.m.Update(pingMsg{})
	h.m = mm.(Model)
	assert.Equal(t, h.m.tickGen, gen)
	assert.Assert(t, h.m.tickSlow)
	mm, cmd := h.m.Update(keyMsg("down"))
	h.m = mm.(Model)
	assert.Assert(t, cmd != nil)
	assert.Equal(t, h.m.tickGen, gen+1)
	assert.Assert(t, !h.m.tickSlow)
	spin := h.m.spin
	mm, cmd = h.m.Update(tickMsg{gen: gen})
	h.m = mm.(Model)
	assert.Equal(t, h.m.spin, spin)
	assert.Assert(t, cmd == nil)
}

// Whatever message wakes the model, the time it stamps is the time of the
// message, not that of the last tick.
func TestAMessageStampsTheCurrentTime(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 160, h: 40, dark: true})
	h.mu.Lock()
	h.clock = h.clock.Add(700 * time.Millisecond)
	h.mu.Unlock()
	mm, _ := h.m.Update(keyMsg("down"))
	h.m = mm.(Model)
	assert.Equal(t, h.m.now, h.clockNow())
}
