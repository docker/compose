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
	"crypto/rand"
	hexEncode "encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
)

// Mouse support needs to know what is under the pointer. The views mark what
// can be clicked with zero-width sequences (an OSC the terminal never sees: they
// are taken out of the frame before it is shown), and one pass over the frame
// turns the marks into rectangles in screen coordinates. Composition (boxes,
// side-by-side panes, modals spliced over a screen) therefore needs no
// bookkeeping of positions: whatever ends up on the screen is what is clickable.

type hitKind int

const (
	hitKeys   hitKind = iota // click = these keys
	hitFocus                 // a service tile: n = its index
	hitTab                   // a tab of the focus card: n
	hitCursor                // a row of a list (screen or overlay): n
	hitCell                  // a cell of a form or a dialog: n = row, n2 = cell in the row
	hitInside                // the body of an overlay: swallows the click
)

type hitAct struct {
	kind hitKind
	keys []string
	n    int
	n2   int
}

// hitReg collects the actions marked while a frame is rendered.
type hitReg struct{ acts []hitAct }

// hit marks s as clickable. A nil register (an overlay hides what is under it,
// tests) leaves s alone.
func (r rend) hit(a hitAct, s string) string {
	if r.reg == nil || s == "" {
		return s
	}
	r.reg.acts = append(r.reg.acts, a)
	return "\x1b]777;h;" + hitNonce + ";" + strconv.Itoa(len(r.reg.acts)-1) + "\x07" + s + "\x1b]777;e;" + hitNonce + "\x07"
}

// hitLines marks every line of a block (a box, a tile) separately.
func (r rend) hitLines(a hitAct, block string) string {
	if r.reg == nil {
		return block
	}
	lines := strings.Split(block, "\n")
	for i, l := range lines {
		lines[i] = r.hit(a, l)
	}
	return strings.Join(lines, "\n")
}

// hitKey marks s as a key press.
func (r rend) hitKey(key string, s string) string {
	if k, ok := clickKey(key); ok {
		return r.hit(hitAct{kind: hitKeys, keys: []string{k}}, s)
	}
	return s
}

// clickKey tells whether the label printed on a keycap is a key that can be
// pressed for the user ("1-9" and "↑↓" are not).
func clickKey(label string) (string, bool) {
	switch label {
	case "enter", "esc", "tab", "space", "up", "down", "left", "right", "pgup", "pgdown", "home", "end", "backspace":
		return label, true
	}
	if strings.HasPrefix(label, "ctrl+") && len(label) == 6 {
		return label, true
	}
	if r := []rune(label); len(r) == 1 && r[0] < 0x2000 {
		return label, true
	}
	return "", false
}

type hitRect struct {
	x0, x1, y int // [x0, x1)
	act       hitAct
}

// hitBox is what the last frame made clickable.
type hitBox struct {
	mu    sync.Mutex
	rects []hitRect
	frame string // the last frame, to tell whether it shows a spinner
}

func (b *hitBox) setFrame(f string) {
	b.mu.Lock()
	b.frame = f
	b.mu.Unlock()
}

func (b *hitBox) spinning() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.ContainsAny(b.frame, spinnerFrames)
}

func (b *hitBox) set(r []hitRect) {
	b.mu.Lock()
	b.rects = r
	b.mu.Unlock()
}

// at returns the narrowest region under the cell.
func (b *hitBox) at(x, y int) (hitAct, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	best, found := hitRect{}, false
	for _, r := range b.rects {
		if r.y == y && x >= r.x0 && x < r.x1 && (!found || r.x1-r.x0 < best.x1-best.x0) {
			best, found = r, true
		}
	}
	return best.act, found
}

// hitNonce is a secret of this process: a string from a compose file or the
// engine cannot contain a valid mark, whatever escape bytes it holds.
var hitNonce = func() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hexEncode.EncodeToString(b[:])
}()

var hitMark = regexp.MustCompile("\x1b\\]777;(?:h;" + hitNonce + ";(\\d+)|e;" + hitNonce + ")\x07")

// extractHits removes the marks from a frame and returns the regions they delimited.
func extractHits(frame string, reg *hitReg) (string, []hitRect) {
	if reg == nil || len(reg.acts) == 0 {
		return frame, nil
	}
	lines := strings.Split(frame, "\n")
	var rects []hitRect
	for y, line := range lines {
		locs := hitMark.FindAllStringSubmatchIndex(line, -1)
		if len(locs) == 0 {
			continue
		}
		var out strings.Builder
		var open []hitRect
		x, last := 0, 0
		for _, loc := range locs {
			seg := line[last:loc[0]]
			out.WriteString(seg)
			x += ansi.StringWidth(seg)
			last = loc[1]
			if loc[2] >= 0 { // a start
				if id, err := strconv.Atoi(line[loc[2]:loc[3]]); err == nil && id < len(reg.acts) {
					open = append(open, hitRect{x0: x, y: y, act: reg.acts[id]})
				}
			} else if n := len(open); n > 0 { // an end
				r := open[n-1]
				open = open[:n-1]
				r.x1 = x
				rects = append(rects, r)
			}
		}
		rest := line[last:]
		out.WriteString(rest)
		x += ansi.StringWidth(rest)
		for _, r := range open { // cut by a truncation: runs to the end of the line
			r.x1 = x
			rects = append(rects, r)
		}
		lines[y] = out.String()
	}
	return strings.Join(lines, "\n"), rects
}
