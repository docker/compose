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

import "strings"

// How a command of `docker compose` is reached from the TUI. The table below
// is the single source of the coverage matrix (docs/tui/COVERAGE.md) and of the
// generic flag form, output viewer and palette entries: a command listed here
// as a form, a viewer or a hand-off offers every one of its visible flags.

// Exec is how a command runs.
type Exec string

// Execution kinds.
const (
	// ExecViewer: read-only, output shown in the scrollable viewer.
	ExecViewer Exec = "viewer"
	// ExecForm: a flag form, then the command runs and its output is shown in
	// the viewer; mutating commands also leave an activity row.
	ExecForm Exec = "form"
	// ExecHandoff: a flag form, then the terminal is handed to the command
	// (interactive: exec, run, attach) and given back when it ends.
	ExecHandoff Exec = "handoff"
	// ExecGroup: only has subcommands.
	ExecGroup Exec = "group"
	// ExecSettings: the global flags, set from the `,` overlay.
	ExecSettings Exec = "settings"
	// ExecNA: not a TUI matter.
	ExecNA Exec = "na"
)

// Status is how a command or a flag is covered.
type Status string

// Coverage statuses.
const (
	StatusCovered Status = "covered"
	StatusPartial Status = "partial"
	StatusNA      Status = "n/a"
	StatusLaunch  Status = "launch" // a flag of `docker compose tui` itself, given when starting it
	StatusHidden  Status = "hidden" // hidden or deprecated in the CLI: not offered
)

// PosKind is what a positional argument is.
type PosKind int

// Positional argument kinds.
const (
	PosText PosKind = iota
	PosService
	PosPath
)

// PosArg is one positional argument of a command.
type PosArg struct {
	Name     string
	Kind     PosKind
	Required bool
	Variadic bool
	Default  string
}

// FlagDisp is the exception to "a form field per visible flag".
type FlagDisp struct {
	Status Status
	Why    string // required for n/a and partial
	Where  string // where it is reached, when it is not the form
	Danger bool   // destroys data or sends it away: red, and the command asks first
	// Required: the form cannot run without it.
	Required bool
	// Mutates: the flag makes a read-only command write (config --output).
	Mutates bool
}

// CommandDisp says how one command is reached.
type CommandDisp struct {
	Exec     Exec
	Mutating bool
	Confirm  bool   // always ask before running
	Key      string // the dedicated key of the cockpit, when there is one
	Pos      []PosArg
	Why      string // for na and partial
	// Defaults are the flags the form starts with set.
	Defaults []FlagValue
	// Foreground: setting one of these flags turns the command into a hand-off
	// (up without -d, up --attach …).
	Foreground []string
	// Unticked: a flag that, when NOT set, turns the command into a hand-off.
	Unticked string
	// AutoYes: the TUI asks before running, so the command gets --yes (no prompt can be answered in the viewer).
	AutoYes bool
	// Focus: the form starts with the focused service marked (the verbs of one service).
	Focus bool
	// ViewerIf: a hand-off command that runs in the viewer instead when one of
	// these flags is set (no terminal is needed: -d, -T).
	ViewerIf []string
	// NeedsProject: the command reads the compose file of the open project.
	NeedsProject bool
	Flags        map[string]FlagDisp
}

func svcs() []PosArg { return []PosArg{{Name: "SERVICE", Kind: PosService, Variadic: true}} }
func svc1() []PosArg { return []PosArg{{Name: "SERVICE", Kind: PosService, Required: true}} }

func viewer(pos []PosArg, project bool, flags map[string]FlagDisp) CommandDisp {
	return CommandDisp{Exec: ExecViewer, Pos: pos, NeedsProject: project, Flags: flags}
}

func autoYes(d CommandDisp) CommandDisp {
	d.AutoYes = true
	return d
}

func defaulted(d CommandDisp, defaults ...FlagValue) CommandDisp {
	d.Defaults = defaults
	return d
}

func focused(d CommandDisp, flags map[string]FlagDisp) CommandDisp {
	d.Focus = true
	if flags != nil {
		d.Flags = flags
	}
	return d
}

func form(key string, confirm bool, pos []PosArg, flags map[string]FlagDisp) CommandDisp {
	return CommandDisp{Exec: ExecForm, Mutating: true, Confirm: confirm, Key: key, Pos: pos, NeedsProject: true, Flags: flags, Focus: key != "" && key != "D" && key != "U" && key != "W"}
}

const statsWhy = "the viewer shows one snapshot (a stream redraws the whole terminal); the tiles and the Stats tab show the live values"

// Dispositions maps a command path to how it is reached. The root has the empty path.
var Dispositions = map[string]CommandDisp{
	"": {Exec: ExecSettings, Flags: map[string]FlagDisp{
		"all-resources":     {Where: "`,` settings"},
		"ansi":              {Status: StatusLaunch, Why: "given when starting the TUI; NO_COLOR and --ansi never are honoured"},
		"compatibility":     {Where: "`,` settings"},
		"dry-run":           {Where: "`,` settings: every command, key or form, then runs as the classic command in the viewer"},
		"env-file":          {Where: "`,` settings"},
		"file":              {Where: "the browser (`o`), the project list, and -f when starting the TUI"},
		"parallel":          {Where: "`,` settings"},
		"profile":           {Where: "`,` settings: the declared profiles are listed, space toggles"},
		"progress":          {Status: StatusPartial, Why: "applies to the commands the TUI runs as the classic command (forms, dry-run); the keys use the TUI's own progress display", Where: "`,` settings"},
		"project-directory": {Where: "the browser (`o`) and the project list"},
		"project-name":      {Where: "the project list; -p when starting the TUI"},
	}},
	"alpha":                         {Exec: ExecGroup},
	"alpha generate":                viewer(nil, false, nil),
	"alpha viz":                     viewer(nil, true, nil),
	"attach":                        {Exec: ExecHandoff, Mutating: true, Pos: svc1(), NeedsProject: true},
	"bridge":                        {Exec: ExecGroup},
	"bridge convert":                autoYes(form("", true, nil, nil)),
	"bridge transformations":        {Exec: ExecGroup},
	"bridge transformations create": form("", false, []PosArg{{Name: "PATH", Kind: PosPath, Required: true}}, nil),
	"bridge transformations list":   viewer(nil, false, nil),
	"build":                         form("", false, svcs(), map[string]FlagDisp{"push": {Danger: true}}),
	"commit":                        form("", false, []PosArg{{Name: "SERVICE", Kind: PosService, Required: true}, {Name: "REPOSITORY[:TAG]"}}, nil),
	"config":                        viewer(svcs(), true, map[string]FlagDisp{"output": {Mutates: true, Why: "writes a file"}}),
	"cp":                            form("", false, []PosArg{{Name: "SRC", Required: true}, {Name: "DEST", Required: true}}, nil),
	"create":                        form("", false, svcs(), nil),
	"down":                          form("D", true, svcs(), map[string]FlagDisp{"volumes": {Danger: true}, "rmi": {Danger: true}}),
	"events":                        viewer(svcs(), true, nil),
	"exec": {
		Exec: ExecHandoff, Mutating: true, NeedsProject: true,
		Pos:      []PosArg{{Name: "SERVICE", Kind: PosService, Required: true}, {Name: "COMMAND", Required: true, Default: "sh"}, {Name: "ARGS", Variadic: true}},
		ViewerIf: []string{"detach", "no-tty"},
	},
	"export": form("", false, svc1(), map[string]FlagDisp{"output": {Required: true, Why: "a tar archive on standard output cannot be shown: the form requires --output"}}),
	"images": viewer(svcs(), true, nil),
	"kill":   form("ctrl+k", true, svcs(), nil),
	"logs":   focused(viewer(svcs(), true, nil), map[string]FlagDisp{"follow": {Where: "form; the cockpit's log canvas follows by default"}}),
	"ls":     viewer(nil, false, nil),
	"pause":  form("p", false, svcs(), nil),
	"port":   viewer([]PosArg{{Name: "SERVICE", Kind: PosService, Required: true}, {Name: "PRIVATE_PORT", Required: true}}, true, nil),
	"ps":     viewer(svcs(), true, map[string]FlagDisp{"quiet": {}}),
	"publish": {
		Exec: ExecForm, Mutating: true, Confirm: true, AutoYes: true, Pos: []PosArg{{Name: "REPOSITORY[:TAG]", Required: true}}, NeedsProject: true,
		Flags: map[string]FlagDisp{"with-env": {Danger: true}},
	},
	"pull":    form("", false, svcs(), nil),
	"push":    form("", true, svcs(), nil),
	"restart": form("r", false, svcs(), nil),
	"rm":      defaulted(form("x", true, svcs(), map[string]FlagDisp{"volumes": {Danger: true}}), FlagValue{Name: "force"}),
	"run": {
		Exec: ExecHandoff, Mutating: true, ViewerIf: []string{"detach", "no-tty"}, NeedsProject: true,
		Pos:   []PosArg{{Name: "SERVICE", Kind: PosService, Required: true}, {Name: "COMMAND"}, {Name: "ARGS", Variadic: true}},
		Flags: map[string]FlagDisp{"detach": {Where: "form; -d runs in the background and is shown as an activity, no hand-off"}},
	},
	"scale": form("", false, []PosArg{{Name: "SERVICE=REPLICAS", Required: true, Variadic: true}}, nil),
	"start": form("S", false, svcs(), nil),
	"stats": defaulted(viewer(svcs(), true, map[string]FlagDisp{"no-stream": {Status: StatusPartial, Why: statsWhy}}), FlagValue{Name: "no-stream"}),
	"stop":  form("s", false, svcs(), nil),
	"top":   focused(viewer(svcs(), true, nil), nil),
	"tui": {
		Exec: ExecNA, Why: "this is the TUI; the classic commands are reached through the palette",
		Flags: map[string]FlagDisp{"read-only": {Status: StatusLaunch, Why: "given when starting the TUI"}},
	},
	"unpause": form("p", false, svcs(), nil),
	"up": {
		Exec: ExecForm, Mutating: true, Key: "U", Pos: svcs(), NeedsProject: true,
		Defaults:   []FlagValue{{Name: "detach"}},
		Unticked:   "detach",
		Foreground: []string{"attach", "no-attach", "attach-dependencies", "abort-on-container-exit", "abort-on-container-failure", "exit-code-from", "watch", "no-color", "no-log-prefix", "timestamps"},
		Flags: map[string]FlagDisp{
			"menu":                    {Status: StatusNA, Why: "the navigation menu of a foreground up is replaced by the cockpit's keys (W watch, D down, the log canvas); classic: docker compose up --menu"},
			"renew-anon-volumes":      {Danger: true},
			"abort-on-container-exit": {Where: "form: runs in the foreground (hand-off)"},
		},
	},
	"version": viewer(nil, false, nil),
	"volumes": viewer(svcs(), true, nil),
	"wait":    form("", false, svcs(), map[string]FlagDisp{"down-project": {Danger: true, Mutates: true}}),
	"watch":   form("W", false, svcs(), nil),
}

// ByPath returns the disposition of a command.
func ByPath(path string) (CommandDisp, bool) {
	d, ok := Dispositions[path]
	return d, ok
}

// FlagStatus is how a flag is covered, why, and where it is reached.
func FlagStatus(path string, f FlagInfo) (Status, string, string) {
	if f.Hidden || f.Deprecated {
		return StatusHidden, "hidden or deprecated in the CLI", ""
	}
	d := Dispositions[path]
	fd := d.Flags[f.Name]
	st := fd.Status
	if st == "" {
		st = StatusCovered
	}
	where := fd.Where
	if where == "" && st == StatusCovered {
		switch d.Exec {
		case ExecViewer, ExecForm, ExecHandoff:
			where = "form field"
		}
	}
	return st, fd.Why, where
}

// SampleValue is a plausible value of a flag, for the examples of the matrix.
func SampleValue(f FlagInfo) []string {
	switch f.Type {
	case "bool":
		if f.Default == "true" {
			return []string{"false"} // the only way to change a flag that is on by default
		}
		return nil
	case "int":
		return []string{"1"}
	case "bytes":
		return []string{"512m"}
	case "filter":
		return []string{"name=VALUE"}
	case "stringArray", "list":
		return []string{"KEY=VALUE"}
	}
	if ch := f.Choices(); len(ch) > 0 {
		for _, c := range ch {
			if c != f.Default {
				return []string{c}
			}
		}
	}
	return []string{strings.ToUpper(f.Name)}
}
