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
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The global flags of `docker compose` (--profile, --env-file, --dry-run,
// --compatibility, --all-resources, --parallel, --progress), set from one form
// and applied to the model the TUI loads and to every command it runs.

// declaredProfiles lists the profiles the open project's services mention.
func (m Model) declaredProfiles() []string {
	seen := map[string]bool{}
	var snap *client.Snapshot
	if m.screen == scrCockpit && m.ck != nil {
		snap = &m.ck.snap
	} else if row, ok := m.proj.selected(); ok {
		if p, ok := m.previews[row.sum.Ref.Name]; ok {
			snap = &p.snap
		}
	}
	if snap != nil {
		for _, s := range snap.Services {
			for _, p := range s.Profiles {
				seen[p] = true
			}
		}
	}
	for _, p := range m.settings.Profiles {
		seen[p] = true
	}
	var out []string
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func (m Model) openSettings() Model {
	s := m.settings
	profiles := m.declaredProfiles()
	f := formState{settings: true, path: "settings", info: client.CommandInfo{Short: "global flags, applied to every command and to the model"}, ref: m.refNow(), services: profiles}
	prof := formField{name: "profile", positive: true, usage: "--profile: enable the services of a profile (space marks; none declared: type names)", marks: map[string]bool{}}
	if len(profiles) > 0 {
		prof.kind = fkServices
		for _, p := range s.Profiles {
			prof.marks[p] = true
		}
	} else {
		prof.kind, prof.text = fkList, strings.Join(s.Profiles, " ")
	}
	f.fields = []formField{
		prof,
		{kind: fkList, name: "env-file", positive: true, usage: "--env-file: alternate environment files, relative to the project directory", text: strings.Join(s.EnvFiles, " ")},
		{kind: fkBool, name: "dry-run", positive: true, usage: "--dry-run: every command runs as the classic command in the viewer, changing nothing", on: s.DryRun},
		{kind: fkBool, name: "compatibility", positive: true, usage: "--compatibility: backward compatibility mode", on: s.Compatibility},
		{kind: fkBool, name: "all-resources", positive: true, usage: "--all-resources: include networks and volumes no service uses", on: s.AllResources},
		{kind: fkInt, name: "parallel", positive: true, usage: "--parallel: max parallelism of the commands run as the classic command (-1 unlimited); the keys use 8", text: zeroEmpty(s.Parallel)},
		{kind: fkChoice, name: "progress", positive: true, usage: "--progress: progress output of the classic commands", choices: progressModes, choice: slices.Index(progressModes, s.Progress)},
	}
	f.opened = f.fingerprint()
	m.ov = overlay{kind: ovForm, fm: f}
	return m
}

var progressModes = []string{"auto", "tty", "plain", "json", "quiet"}

func zeroEmpty(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// settingsOf reads the settings back from the form.
func (f formState) settingsOf() client.Settings {
	var s client.Settings
	for _, fl := range f.fields {
		switch fl.name {
		case "profile":
			if fl.kind == fkServices {
				for _, p := range f.services {
					if fl.marks[p] {
						s.Profiles = append(s.Profiles, p)
					}
				}
			} else {
				s.Profiles = shellSplit(fl.text)
			}
		case "env-file":
			s.EnvFiles = shellSplit(fl.text)
		case "dry-run":
			s.DryRun = fl.on
		case "compatibility":
			s.Compatibility = fl.on
		case "all-resources":
			s.AllResources = fl.on
		case "parallel":
			s.Parallel, _ = strconv.Atoi(strings.TrimSpace(fl.text))
		case "progress":
			if fl.choice >= 0 {
				s.Progress = fl.choices[fl.choice]
			}
		}
	}
	return s
}

// ApplySettings puts the settings in force: on the open project (a fresh read
// of the compose file and the containers) and on the next one.
func (m Model) applySettings(s client.Settings) (Model, tea.Cmd) {
	m.ov = overlay{}
	m.settings = s
	if m.ck != nil {
		c := m.ck.clone()
		c.ref.Settings = s
		c.refreshDue, c.lastRefresh = true, m.now.Add(-time.Minute)
		m.ck = c
	}
	text := "settings: none (defaults)"
	if !s.IsZero() {
		text = "settings: " + client.ShellJoin(s.Args())
	}
	return m.toast(text, false)
}

// settingsPills shows what is not the default, so that a dry run or a profile is never a surprise.
func (m Model) settingsPills(r rend) string {
	t := r.t
	s := m.settings
	var out string
	if s.DryRun {
		out += r.sp(1) + r.pill("MODE", "DRY-RUN", t.warnBg, t.warn)
	}
	if len(s.Profiles) > 0 {
		out += r.sp(1) + r.pill("PROFILE", strings.Join(s.Profiles, ","), t.keyBg, t.fg)
	}
	if len(s.EnvFiles) > 0 {
		out += r.sp(1) + r.pill("ENV", strings.Join(s.EnvFiles, ","), t.keyBg, t.fg)
	}
	return out
}
