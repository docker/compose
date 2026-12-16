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
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/logbuf"
)

// problem is a service the cockpit flags.
type problem struct {
	service string
	state   client.State
	blocker string // dependency the service waits on, when one is not healthy
	blockSt client.State
}

// problemsOf lists the faulty services of snap, in strip order.
func problemsOf(snap client.Snapshot) []problem {
	var out []problem
	for _, s := range snap.Services {
		st := s.State()
		if !st.Faulty() {
			continue
		}
		p := problem{service: s.Name, state: st}
		for _, d := range s.DependsOn {
			if d.Condition != "service_healthy" {
				continue
			}
			if dep, ok := snap.Service(d.Service); ok && dep.State() != client.StateHealthy {
				p.blocker, p.blockSt = d.Service, dep.State()
				break
			}
		}
		out = append(out, p)
	}
	return out
}

// counts tallies the services by display state.
type counts struct{ total, ok, running, bad, starting, down int }

func countsOf(snap client.Snapshot) counts {
	c := counts{}
	for _, s := range snap.Services {
		if s.Disabled {
			continue // kept out by a profile: neither up nor down
		}
		c.total++
		switch st := s.State(); {
		case st == client.StateHealthy || st == client.StateDone:
			c.ok++
		case st == client.StateRunning:
			c.running++
		case st.Faulty():
			c.bad++
		case st == client.StateStarting || st == client.StateBuilding:
			c.starting++
		default:
			c.down++
		}
	}
	return c
}

func containerCount(snap client.Snapshot) int {
	n := 0
	for _, s := range snap.Services {
		n += len(s.Containers)
	}
	return n
}

var errLine = regexp.MustCompile(`(?i)\b(error|fatal|panic|exception|traceback)\b`)

// isErrorLine is the heuristic behind "recent errors" (labelled as such).
func isErrorLine(s string) bool { return errLine.MatchString(s) }

// recentErrors returns the last n error-looking lines of a service among its
// last 200 lines, newest first, collapsing repeats.
type errSummary struct {
	Line  logbuf.Line
	Count int
}

func recentErrors(buf *logbuf.Buffer, service string, n int) []errSummary {
	lines := buf.Recent(service, 200)
	var out []errSummary
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if l.Note || !isErrorLine(l.Text) {
			continue
		}
		key := normalizeLine(l.Text)
		merged := false
		for j := range out {
			if normalizeLine(out[j].Line.Text) == key {
				out[j].Count++
				merged = true
				break
			}
		}
		if !merged && len(out) < n {
			out = append(out, errSummary{Line: l, Count: 1})
		}
	}
	return out
}

var digits = regexp.MustCompile(`\d+`)

func normalizeLine(s string) string { return digits.ReplaceAllString(s, "#") }

// level splits a leading log level token from the message.
func level(text string) (lvl, rest string) {
	i := strings.IndexAny(text, " \t")
	if i <= 0 {
		return "", text
	}
	switch strings.ToUpper(strings.Trim(text[:i], "[]:")) {
	case "ERROR", "ERR", "FATAL", "PANIC", "WARN", "WARNING", "INFO", "INF", "DEBUG", "LOG", "TRACE":
		return strings.Trim(text[:i], "[]:"), strings.TrimLeft(text[i:], " \t")
	}
	return "", text
}

// watchEvent is what a line of the watch log means (gap G3: the SDK reports
// free text only, so the strings are pinned by tests).
type watchEvent struct {
	kind    string // enabled, disabled, sync, rebuild, built, failed, note
	service string
	text    string
}

var quoted = regexp.MustCompile(`"([^"]*)"`)

func parseWatch(line string) watchEvent {
	ev := watchEvent{kind: "note", text: line}
	if m := quoted.FindStringSubmatch(line); m != nil {
		ev.service = m[1]
	}
	switch {
	case strings.HasPrefix(line, "Watch enabled"):
		ev.kind = "enabled"
	case strings.HasPrefix(line, "Watch disabled"):
		ev.kind = "disabled"
	case strings.HasPrefix(line, "Syncing service"):
		ev.kind = "sync"
	case strings.HasPrefix(line, "Rebuilding service"):
		ev.kind = "rebuild"
	case strings.Contains(line, "successfully built"):
		ev.kind = "built"
	case strings.HasPrefix(line, "Build failed"), strings.HasPrefix(line, "Failed to"):
		ev.kind = "failed"
	}
	return ev
}

// since renders a compact duration: 41s, 2m14s, 3h05m.
func since(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}
