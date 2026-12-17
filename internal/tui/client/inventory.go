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

package client

import (
	"regexp"
	"strings"
)

// FlagInfo is one flag of the cobra tree of `docker compose`, as generated
// into flags_gen.go (never edited by hand: `go test ./internal/tui/coverage -update`).
type FlagInfo struct {
	Name       string
	Short      string
	Type       string // pflag's Value.Type(): bool, string, int, stringArray, list, bytes, filter…
	Default    string
	Usage      string
	Hidden     bool
	Deprecated bool
}

var choicesRE = regexp.MustCompile(`\(("[^"]+"(?:\|"[^"]+")+)\)`)

// Choices extracts the allowed values written in the usage text: ("a"|"b"|"c").
func (f FlagInfo) Choices() []string {
	m := choicesRE.FindStringSubmatch(f.Usage)
	if m == nil {
		return nil
	}
	var out []string
	for _, p := range strings.Split(m[1], "|") {
		out = append(out, strings.Trim(p, `"`))
	}
	return out
}

// CommandInfo is one command of the tree. The root has the empty Path and
// holds the global flags.
type CommandInfo struct {
	Path   string // "up", "alpha generate", "bridge transformations create"
	Use    string
	Short  string
	Hidden bool
	Flags  []FlagInfo // the flags the command owns, hidden ones included
}

// Command returns the inventory entry of a path.
func Command(path string) (CommandInfo, bool) {
	for _, c := range Inventory {
		if c.Path == path {
			return c, true
		}
	}
	return CommandInfo{}, false
}
