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

// Package logbuf is the bounded log store of the cockpit: one ring per
// service, so that a chatty service cannot evict the lines of the others,
// merged on read by arrival order.
package logbuf

import (
	"strings"
	"time"
)

// Line is a stored log line.
type Line struct {
	Seq     uint64
	Time    time.Time
	Service string
	Replica string
	Text    string
	Stderr  bool
	Note    bool
}

type ring struct {
	lines []Line
	start int
}

func (r *ring) push(l Line, capacity int) {
	if len(r.lines) < capacity {
		r.lines = append(r.lines, l)
		return
	}
	r.lines[r.start] = l
	r.start = (r.start + 1) % len(r.lines)
}

func (r *ring) at(i int) Line { return r.lines[(r.start+i)%len(r.lines)] }

// Buffer holds the lines of every service.
type Buffer struct {
	perService int
	seq        uint64
	rings      map[string]*ring
	order      []string
}

// New returns a buffer keeping at most perService lines of each service.
func New(perService int) *Buffer {
	return &Buffer{perService: max(perService, 1), rings: map[string]*ring{}}
}

// Add stores lines, in arrival order.
func (b *Buffer) Add(lines ...Line) {
	for _, l := range lines {
		b.seq++
		l.Seq = b.seq
		r, ok := b.rings[l.Service]
		if !ok {
			r = &ring{}
			b.rings[l.Service] = r
			b.order = append(b.order, l.Service)
		}
		r.push(l, b.perService)
	}
}

// Len is the number of stored lines.
func (b *Buffer) Len() int {
	n := 0
	for _, r := range b.rings {
		n += len(r.lines)
	}
	return n
}

// Filter selects lines.
type Filter struct {
	// Services restricts to these services; nil or empty means all.
	Services map[string]bool
	// Query keeps the lines containing it, case-insensitively.
	Query string
}

// Matches reports whether the line passes the filter.
func (f Filter) Matches(l Line) bool { return f.match(l, strings.ToLower(f.Query)) }

func (f Filter) match(l Line, q string) bool {
	if len(f.Services) > 0 && !f.Services[l.Service] {
		return false
	}
	return q == "" || l.Note || strings.Contains(strings.ToLower(l.Text), q)
}

// Window returns up to height lines ending skip matching lines before the
// newest one, oldest first, together with the number of matching lines that are
// newer than the window.
func (b *Buffer) Window(f Filter, height, skip int) (lines []Line, newer int) {
	if height <= 0 {
		return nil, 0
	}
	q := strings.ToLower(f.Query)
	idx := make([]int, len(b.order)) // per-ring cursor, from the newest
	rs := make([]*ring, len(b.order))
	for i, name := range b.order {
		rs[i] = b.rings[name]
		idx[i] = len(rs[i].lines) - 1
	}
	out := make([]Line, 0, height)
	seen := 0
	for len(out) < height {
		best := -1
		var bestLine Line
		for i, r := range rs {
			for idx[i] >= 0 && !f.match(r.at(idx[i]), q) {
				idx[i]--
			}
			if idx[i] < 0 {
				continue
			}
			if l := r.at(idx[i]); best < 0 || isNewer(l, bestLine) {
				best, bestLine = i, l
			}
		}
		if best < 0 {
			break
		}
		l := rs[best].at(idx[best])
		idx[best]--
		if seen < skip {
			seen++
			continue
		}
		out = append(out, l)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, seen
}

// isNewer orders lines by their own timestamp, then by arrival: each ring is
// chronological, so merging by time interleaves services correctly even when
// their tails were fetched one container after the other.
func isNewer(a, b Line) bool {
	if !a.Time.Equal(b.Time) && !a.Time.IsZero() && !b.Time.IsZero() {
		return a.Time.After(b.Time)
	}
	return a.Seq > b.Seq
}

// Recent returns the last n lines of one service, oldest first.
func (b *Buffer) Recent(service string, n int) []Line {
	r := b.rings[service]
	if r == nil {
		return nil
	}
	n = min(n, len(r.lines))
	out := make([]Line, 0, n)
	for i := len(r.lines) - n; i < len(r.lines); i++ {
		out = append(out, r.at(i))
	}
	return out
}

// Count returns how many lines match the filter.
func (b *Buffer) Count(f Filter) int {
	if len(f.Services) == 0 && f.Query == "" {
		return b.Len()
	}
	q := strings.ToLower(f.Query)
	n := 0
	for _, r := range b.rings {
		for i := range r.lines {
			if f.match(r.at(i), q) {
				n++
			}
		}
	}
	return n
}
