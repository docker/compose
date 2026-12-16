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

// Package client is the only door between the TUI and Compose: the UI is
// written against the Client interface, never against Compose internals.
// Package sdk implements it on the public SDK (pkg/api) and the Engine API,
// package fake implements it in memory for tests and the VHS demos.
package client

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Ref identifies a project. Name is the engine-side project name (the
// com.docker.compose.project label); ConfigFiles and WorkingDir are empty in
// label-only mode, when the project is known from its containers alone.
type Ref struct {
	Name        string
	WorkingDir  string
	ConfigFiles []string
	// Problem is why the compose file of this project cannot be loaded
	// (invalid or unparsable): the project is then known by name only.
	Problem string
	// Settings are the global flags applied to this project (the `,` overlay).
	Settings Settings
}

// HasModel reports whether the compose file(s) of the project are known.
func (r Ref) HasModel() bool { return len(r.ConfigFiles) > 0 }

// Env describes the engine the TUI talks to.
type Env struct {
	Context       string // docker context name
	Host          string // daemon endpoint
	ServerVersion string // version of the engine, once it answered
	// ComposeVersion is the version of this Compose, as `docker compose version`
	// prints it ("v2.40.3", "1da84f7.m" for a make build, "dev abc1234" otherwise).
	ComposeVersion string
}

// ProjectSummary is one row of the project list (`docker compose ls`).
type ProjectSummary struct {
	Ref     Ref
	Status  string // raw, e.g. "running(3), exited(1)"
	Running int
	Stopped int
	// Here is true for the project resolved from the working directory.
	Here bool
}

// State is the display state of a container or a service.
type State int

// Display states, in the order of the design system status vocabulary.
const (
	StateNotCreated State = iota
	StateStarting
	StateRunning
	StateHealthy
	StateUnhealthy
	StateRestarting
	StateExited
	StateFailed
	StatePaused
	StateBuilding
	// StateDone is a run-to-completion service or job that ended with exit code 0.
	StateDone
)

func (s State) String() string {
	switch s {
	case StateNotCreated:
		return "not created"
	case StateStarting:
		return "starting"
	case StateRunning:
		return "running"
	case StateHealthy:
		return "healthy"
	case StateUnhealthy:
		return "unhealthy"
	case StateRestarting:
		return "restarting"
	case StateExited:
		return "exited"
	case StateFailed:
		return "failed"
	case StatePaused:
		return "paused"
	case StateBuilding:
		return "building"
	case StateDone:
		return "done"
	}
	return "unknown"
}

// Faulty reports whether the state is a problem the cockpit must flag.
func (s State) Faulty() bool { return s == StateUnhealthy || s == StateFailed || s == StateRestarting }

// Container is one replica of a service.
type Container struct {
	ID       string
	Name     string
	Number   int
	State    State
	Status   string // engine text, e.g. "Up 3 minutes (unhealthy)"
	ExitCode int
	Created  time.Time
	OneOff   bool
	Ports    []Port
}

// Port is a published port.
type Port struct {
	Host   string
	Public int
	Target int
	Proto  string
}

// Dependency is one depends_on edge of the model.
type Dependency struct {
	Service   string
	Condition string
	Required  bool
}

// WatchRule is one develop.watch rule of the model.
type WatchRule struct {
	Action string // sync, rebuild, sync+restart…
	Path   string
	Target string
}

// Service is a service of the project with its live state.
type Service struct {
	Name        string
	Image       string
	Built       bool   // has a build section
	Desired     int    // replicas wanted by the model (0 in label-only mode)
	Healthcheck string // probe command, empty when none
	DependsOn   []Dependency
	Watch       []WatchRule
	Containers  []Container
	// Orphan marks containers whose service is no longer in the compose file.
	Orphan bool
	// Disabled marks a service that a profile keeps out of the project; Profiles names them.
	Disabled bool
	Profiles []string
	// Job marks a declared job (the `jobs:` section): it has no container until it runs.
	Job      bool
	Schedule string // "manual" or the cron expressions, for a job
	JobRun   *JobRun
	// OneShot marks a run-to-completion service: another service waits for it to complete.
	OneShot bool
	// Since is the oldest start of the current state, when known.
	Since time.Time
}

// JobRun is the last run of a job started from the TUI.
type JobRun struct {
	Running  bool
	ExitCode int
	Started  time.Time
	Ended    time.Time
}

// State folds the containers into one state for the strip.
func (s Service) State() State {
	if s.Job {
		switch r := s.JobRun; {
		case r == nil:
			return StateNotCreated
		case r.Running:
			return StateBuilding
		case r.ExitCode == 0:
			return StateDone
		}
		return StateFailed
	}
	if len(s.Containers) == 0 {
		return StateNotCreated
	}
	if s.OneShot && s.completed() {
		return StateDone
	}
	worst := StateNotCreated
	rank := func(st State) int {
		switch st {
		case StateUnhealthy, StateFailed:
			return 6
		case StateRestarting:
			return 5
		case StateStarting, StateBuilding:
			return 4
		case StatePaused:
			return 3
		case StateExited:
			return 2
		case StateRunning:
			return 1
		case StateHealthy:
			return 1
		}
		return 0
	}
	seen := false
	allHealthy := true
	for _, c := range s.Containers {
		if !seen || rank(c.State) > rank(worst) {
			worst = c.State
		}
		seen = true
		if c.State != StateHealthy {
			allHealthy = false
		}
	}
	if allHealthy {
		return StateHealthy
	}
	return worst
}

// completed reports containers that all exited with code 0.
func (s Service) completed() bool {
	for _, c := range s.Containers {
		if c.State != StateExited || c.ExitCode != 0 {
			return false
		}
	}
	return true
}

// Ports returns the ports published by the service's containers.
func (s Service) Ports() []Port {
	var out []Port
	seen := map[Port]bool{}
	for _, c := range s.Containers {
		for _, p := range c.Ports {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// Snapshot is the state of a project at one instant.
type Snapshot struct {
	Ref      Ref
	Services []Service // in the order of the compose files (alphabetical for what they do not name), orphans included
	Loaded   bool      // the model was loaded (false = label-only)
	LoadErr  string    // why the model could not be loaded, when it could not
	// Volumes and Networks are what a down removes (declared by the project, not external).
	Volumes  []string
	Networks []string
	// OneOffs counts the `docker compose run` containers (left out of Services).
	OneOffs int
	// ConfigModTime is the latest modification time of the compose files (zero when unknown).
	ConfigModTime time.Time
	Taken         time.Time
}

// Service returns the named service.
func (s Snapshot) Service(name string) (Service, bool) {
	for _, svc := range s.Services {
		if svc.Name == name {
			return svc, true
		}
	}
	return Service{}, false
}

// HasContainers reports whether any container exists.
func (s Snapshot) HasContainers() bool {
	for _, svc := range s.Services {
		if len(svc.Containers) > 0 {
			return true
		}
	}
	return false
}

// Event is a container event of the project.
type Event struct {
	Time      time.Time
	Service   string
	Container string
	Action    string // raw engine action, e.g. "health_status: unhealthy", "die", "start"
	ExitCode  string
}

// LogLine is one line of container output.
type LogLine struct {
	Time    time.Time
	Service string
	Replica string // container name
	Text    string
	Stderr  bool
	// Note marks a synthetic line (watch sync, restart separator).
	Note bool
}

// LogsOpts selects what Logs streams.
type LogsOpts struct {
	Tail  int
	Since time.Time
}

// OpKind is a kind of operation the cockpit can run.
type OpKind string

// Operations.
const (
	OpUp       OpKind = "up"
	OpDown     OpKind = "down"
	OpRestart  OpKind = "restart"
	OpStop     OpKind = "stop"
	OpStart    OpKind = "start"
	OpPause    OpKind = "pause"
	OpUnpause  OpKind = "unpause"
	OpBuild    OpKind = "build" // rebuild: up -d --build
	OpRecreate OpKind = "recreate"
	OpRemove   OpKind = "rm"
	OpKill     OpKind = "kill"
	OpPull     OpKind = "pull"
	OpWatch    OpKind = "watch"
	OpRun      OpKind = "run" // run a job to completion
)

// Action is a request to run an operation.
type Action struct {
	Kind     OpKind
	Services []string // empty = every service
	// Down options. Volumes and Images delete data, they are opt-in.
	Volumes bool
	Orphans bool
	Images  bool
	// Up options (OpUp, OpBuild, OpRecreate).
	Build BuildMode // "" = the images that are missing are built
	Pull  PullMode  // "" = each service's own pull_policy
	// Generic command (the palette, the flag forms): Command is the path
	// ("stop", "alpha generate"), Flags the flags set, Services and Args the
	// positional arguments. Kind is then only a hint (OpRun, OpDown…) for the
	// activity row.
	Command string
	Flags   []FlagValue
	Args    []string
}

// BuildMode is the build policy of an up: --build, --no-build or neither.
type BuildMode string

// Build modes.
const (
	BuildDefault BuildMode = ""
	BuildAlways  BuildMode = "always" // up --build: every selected service with a build section
	BuildNever   BuildMode = "never"  // up --no-build
)

// PullMode is the --pull policy of an up.
type PullMode string

// Pull modes.
const (
	PullDefault PullMode = ""
	PullAlways  PullMode = "always"
	PullMissing PullMode = "missing"
	PullNever   PullMode = "never"
)

// BuildsAlways tells whether the images with a build section are rebuilt:
// the explicit mode, or the rebuild operation itself.
func (a Action) BuildsAlways() bool {
	return a.Build == BuildAlways || (a.Kind == OpBuild && a.Build == BuildDefault)
}

// OpUpdate is a progress notification of a running operation.
type OpUpdate struct {
	Resource string
	Text     string
	Status   string // working, done, warning, error
	Percent  int
}

// Inspection is the engine's view of one container, for the diagnosis card.
type Inspection struct {
	Container  string
	Status     string // health status: starting, healthy, unhealthy, "" when no healthcheck
	FailStreak int
	Probe      Probe
	Probes     []ProbeResult // newest first
	OOMKilled  bool
	ExitCode   int
	Restarts   int
	StartedAt  time.Time
	StateError string
}

// Probe is the healthcheck configuration.
type Probe struct {
	Test        string
	Interval    time.Duration
	Timeout     time.Duration
	Retries     int
	StartPeriod time.Duration
}

// ProbeResult is one recorded run of a healthcheck.
type ProbeResult struct {
	Start    time.Time
	Duration time.Duration
	ExitCode int
	Output   string
}

// DirEntry is a file or directory entry of the browser.
type DirEntry struct {
	Name string
	Dir  bool
}

// Client is everything the TUI needs from Compose and the engine. Methods that
// block (Events, Logs, Run, Watch) return when ctx is cancelled or the work
// ends; they report through their sink, which may be called from any goroutine.
type Client interface {
	Env() Env
	// Ping checks that the engine answers.
	Ping(ctx context.Context) error
	// Projects lists the projects known to the engine, including stopped ones.
	Projects(ctx context.Context) ([]ProjectSummary, error)
	// Resolve returns the project of the working directory and flags, or nil
	// when there is none (never an error for a missing compose file).
	Resolve(ctx context.Context) (*Ref, error)
	// Open loads the compose file(s) at paths and returns the project they define.
	Open(ctx context.Context, paths []string) (Ref, error)
	// Snapshot reads the state of the project.
	Snapshot(ctx context.Context, ref Ref) (Snapshot, error)
	// Events streams container events until ctx ends.
	Events(ctx context.Context, ref Ref, since time.Time, sink func(Event)) error
	// Logs streams the merged logs of every service until ctx ends. It
	// re-arms itself when the engine ends the stream (gap G5).
	Logs(ctx context.Context, ref Ref, opts LogsOpts, sink func(LogLine)) error
	// Run runs one operation and blocks until it finished.
	Run(ctx context.Context, ref Ref, act Action, sink func(OpUpdate)) error
	// Watch runs watch mode (after a detached up when needed) until ctx ends.
	Watch(ctx context.Context, ref Ref, sink func(LogLine)) error
	// Inspect reads the engine's view of the first container of the service.
	Inspect(ctx context.Context, ref Ref, service string) (Inspection, error)
	// RunJob runs a declared job to completion (`docker compose run --rm`),
	// streaming its output, and returns its exit code.
	RunJob(ctx context.Context, ref Ref, name string, sink func(LogLine)) (int, error)
	// Shell returns the command that opens a shell in the service, for tea.ExecProcess.
	Shell(ref Ref, service string) (*exec.Cmd, error)
	// Output runs the classic command of act in the project's directory and
	// streams its output line by line; it returns the exit code.
	Output(ctx context.Context, ref Ref, act Action, sink func(LogLine)) (int, error)
	// Command returns the classic command of act, for tea.ExecProcess (interactive hand-off).
	Command(ref Ref, act Action) (*exec.Cmd, error)
	// Stats samples the resource usage of containers (gap G1: one-shot
	// Engine stats). The answer has one entry per id, in order; OK is false
	// for a container that could not be sampled, HasCPU is false on its
	// first sample (CPU is a delta between two samples).
	Stats(ctx context.Context, ids []string) ([]Usage, error)
}

// Usage is one sample of a container's CPU and memory.
type Usage struct {
	ID       string
	CPU      float64 // percent of one CPU, like docker stats (may exceed 100)
	Mem      uint64  // bytes, cache excluded
	MemLimit uint64  // bytes, 0 = unlimited / unknown
	OK       bool    // the container was sampled (Mem is valid)
	HasCPU   bool    // CPU is valid
}

// FlagValue is a flag of a generic command, in the order it is shown.
// A boolean flag has no value; a list flag has one value per occurrence.
type FlagValue struct {
	Name   string
	Values []string
}

// Settings are the global flags of `docker compose` the TUI applies to every
// command it runs and to the model it loads (the `,` overlay).
type Settings struct {
	Profiles      []string
	EnvFiles      []string
	DryRun        bool
	Compatibility bool
	AllResources  bool
	Parallel      int // 0 = the CLI default (unlimited)
	Progress      string
}

// IsZero reports whether no global flag is set.
func (s Settings) IsZero() bool {
	return len(s.Profiles) == 0 && len(s.EnvFiles) == 0 && !s.DryRun && !s.Compatibility && !s.AllResources && s.Parallel == 0 && s.Progress == ""
}

// Args renders the settings as the flags that follow `docker compose`.
func (s Settings) Args() []string {
	var out []string
	for _, p := range s.Profiles {
		out = append(out, "--profile", p)
	}
	for _, f := range s.EnvFiles {
		out = append(out, "--env-file", f)
	}
	if s.DryRun {
		out = append(out, "--dry-run")
	}
	if s.Compatibility {
		out = append(out, "--compatibility")
	}
	if s.AllResources {
		out = append(out, "--all-resources")
	}
	if s.Parallel != 0 {
		out = append(out, "--parallel", strconv.Itoa(s.Parallel))
	}
	if s.Progress != "" {
		out = append(out, "--progress", s.Progress)
	}
	return out
}

var defaultFileNames = map[string]bool{
	"compose.yaml": true, "compose.yml": true, "docker-compose.yaml": true, "docker-compose.yml": true,
	"compose.override.yaml": true, "compose.override.yml": true, "docker-compose.override.yaml": true, "docker-compose.override.yml": true,
}

// displayPrefix is what comes after `docker compose` in the command shown to
// the user: the project when it is known by name only, the files when they are
// not the ones compose finds by itself, then the global settings.
func (r Ref) displayPrefix() []string {
	var out []string
	if r.Name != "" && (!r.HasModel() || r.Name != defaultProjectName(r.WorkingDir)) {
		out = append(out, "-p", r.Name)
	}
	if r.projectDirDiffers() {
		out = append(out, "--project-directory", r.WorkingDir)
	}
	for _, f := range r.ConfigFiles {
		if !defaultFileNames[filepath.Base(f)] {
			for _, g := range r.ConfigFiles {
				out = append(out, "-f", g)
			}
			break
		}
	}
	return append(out, r.Settings.Args()...)
}

// projectDirDiffers: compose takes the project directory from the first file,
// unless told otherwise, and the model must be the one the TUI shows.
func (r Ref) projectDirDiffers() bool {
	return r.WorkingDir != "" && len(r.ConfigFiles) > 0 && filepath.Clean(filepath.Dir(r.ConfigFiles[0])) != filepath.Clean(r.WorkingDir)
}

// defaultProjectName is the name compose derives from a directory.
func defaultProjectName(dir string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(filepath.Base(dir)) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// ExecPrefix is the prefix of the command the TUI really runs: always the
// files and the project name, so that the command acts on this project
// whatever the directory it is run from.
func (r Ref) ExecPrefix() []string {
	var out []string
	for _, f := range r.ConfigFiles {
		out = append(out, "-f", f)
	}
	if r.projectDirDiffers() {
		out = append(out, "--project-directory", r.WorkingDir)
	}
	if r.Name != "" {
		out = append(out, "-p", r.Name)
	}
	return append(out, r.Settings.Args()...)
}

// Argv returns the arguments of the action after `docker compose` and its prefix.
func (a Action) Argv() []string {
	if a.Command != "" {
		out := strings.Fields(a.Command)
		for _, f := range a.Flags {
			if len(f.Values) == 0 {
				out = append(out, flagWord(a.Command, f.Name))
			}
			for _, v := range f.Values {
				if isBoolFlag(a.Command, f.Name) {
					out = append(out, "--"+f.Name+"="+v) // --pause=false
				} else {
					out = append(out, "--"+f.Name, v)
				}
			}
		}
		out = append(out, a.Services...)
		return append(out, a.Args...)
	}
	svc := a.Services
	switch a.Kind {
	case OpUp, OpBuild, OpRecreate:
		out := []string{"up", "-d"}
		switch {
		case a.BuildsAlways():
			out = append(out, "--build")
		case a.Build == BuildNever:
			out = append(out, "--no-build")
		}
		if a.Pull != PullDefault {
			out = append(out, "--pull", string(a.Pull))
		}
		if a.Kind == OpRecreate {
			out = append(out, "--force-recreate")
		}
		return append(out, svc...)
	case OpDown:
		out := []string{"down"}
		if a.Orphans {
			out = append(out, "--remove-orphans")
		}
		if a.Volumes {
			out = append(out, "--volumes")
		}
		if a.Images {
			out = append(out, "--rmi", "all")
		}
		return out
	case OpRemove:
		return append([]string{"rm", "-f"}, svc...)
	case OpWatch:
		return append([]string{"watch"}, svc...)
	case OpRun:
		return append([]string{"run", "--rm"}, svc...)
	}
	return append([]string{string(a.Kind)}, svc...)
}

func isBoolFlag(path, name string) bool {
	if info, ok := Command(path); ok {
		for _, f := range info.Flags {
			if f.Name == name {
				return f.Type == "bool"
			}
		}
	}
	return false
}

// flagWord is a boolean flag as it is usually typed: -d, not --detach.
func flagWord(path, name string) string {
	if info, ok := Command(path); ok {
		for _, f := range info.Flags {
			if f.Name == name && f.Short != "" && f.Type == "bool" {
				return "-" + f.Short
			}
		}
	}
	return "--" + name
}

// CLI returns the `docker compose …` command line equivalent to act.
func (a Action) CLI(ref Ref) string {
	return ShellJoin(append(append([]string{"docker", "compose"}, ref.displayPrefix()...), a.Argv()...))
}

// ShellJoin quotes the words that need it and joins them with spaces.
func ShellJoin(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = shellQuote(w)
	}
	return strings.Join(out, " ")
}

func shellQuote(w string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@%+,", r)
	}
	if w != "" && strings.IndexFunc(w, func(r rune) bool { return !safe(r) }) < 0 {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}
