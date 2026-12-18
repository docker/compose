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

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/versions"
	"gotest.tools/v3/icmd"
	"gotest.tools/v3/poll"

	"github.com/docker/compose/v5/internal/build"
)

// Scenario is a thin declarative layer over the e2e CLI helpers: a test reads
// as a compose.yaml, a sequence of steps (command + expected observables) and
// nothing else. Project naming, cleanup and failure diagnostics (transcript,
// project state, engine events, container logs) are handled by the framework.
//
// Steps execute eagerly: each Step call runs its command, snapshots the
// project containers and evaluates the checks, failing the test with a full
// scenario report on the first unmet expectation.
type Scenario struct {
	t        *testing.T
	cli      *CLI
	intent   string
	project  string
	file     string
	remote   string
	rootArgs []string
	env      []string
	parallel bool
	start    time.Time
	deferred []Action
	steps    []stepRecord
	snaps    []snapshot
}

type stepRecord struct {
	name     string
	command  string
	result   *icmd.Result
	duration time.Duration
}

// containerState is the per-container state captured after each step, used by
// cross-step checks such as NotRecreated or LabelUnchanged.
type containerState struct {
	ID        string
	Name      string
	State     string
	ExitCode  int
	StartedAt string
	OneOff    bool
	Labels    map[string]string
}

// snapshot maps a service name to its containers — long-lived and one-off
// (run) alike — sorted by name.
type snapshot map[string][]containerState

// service returns the service's long-lived containers, one-offs excluded.
func (s snapshot) service(name string) []containerState {
	var containers []containerState
	for _, c := range s[name] {
		if !c.OneOff {
			containers = append(containers, c)
		}
	}
	return containers
}

// oneOffs returns the service's one-off (run) containers.
func (s snapshot) oneOffs(name string) []containerState {
	var containers []containerState
	for _, c := range s[name] {
		if c.OneOff {
			containers = append(containers, c)
		}
	}
	return containers
}

// ScenarioOption customizes a Scenario at creation time.
type ScenarioOption func(*Scenario)

// Serial disables the default parallel execution, for scenarios that mutate
// shared daemon state (e.g. removing images other tests may pull).
func Serial() ScenarioOption {
	return func(s *Scenario) { s.parallel = false }
}

// NewScenario creates a scenario named after the test, with a unique project
// name, an isolated CLI instance and automatic `down` cleanup registered.
// The intent is a one-line statement of the behavior being locked, displayed
// in logs and failure reports.
func NewScenario(t *testing.T, intent string, opts ...ScenarioOption) *Scenario {
	t.Helper()
	s := &Scenario{
		t:        t,
		intent:   intent,
		parallel: true,
		project:  projectNameFor(t.Name()),
		start:    time.Now(),
		snaps:    []snapshot{{}},
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.parallel {
		s.cli = NewParallelCLI(t)
	} else {
		s.cli = NewCLI(t)
	}
	t.Logf("scenario: %s (project %s)", intent, s.project)
	s.anchorTestdata()

	// start from — and return to — a clean slate, whatever previous runs left
	s.cli.RunDockerComposeCmdNoCheck(t, "--project-name", s.project, "down", "-v", "--remove-orphans", "--timeout", "0")
	t.Cleanup(func() {
		if t.Failed() && os.Getenv("E2E_KEEP_FAILED") != "" {
			t.Logf("E2E_KEEP_FAILED set: keeping project %s alive for inspection (docker ps --filter label=com.docker.compose.project=%s)", s.project, s.project)
			return
		}
		s.cli.RunDockerComposeCmdNoCheck(t, "--project-name", s.project, "down", "-v", "--remove-orphans", "--timeout", "0")
		for _, action := range s.deferred {
			_ = icmd.RunCmd(s.command(action))
		}
	})
	return s
}

// projectNameFor derives a valid, readable compose project name from a test
// name: TestUpDryRunMissingImage -> e2e-up-dry-run-missing-image.
func projectNameFor(testName string) string {
	name := strings.TrimPrefix(testName, "Test")
	var b strings.Builder
	var prev rune
	for i, r := range name {
		switch {
		case unicode.IsUpper(r):
			if i > 0 && !unicode.IsUpper(prev) {
				b.WriteRune('-')
			}
			b.WriteRune(unicode.ToLower(r))
		case unicode.IsLower(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			// `--` for the subtest separator so TestFoo/bar and TestFooBar
			// cannot collide on the same project name
			if r == '/' {
				b.WriteString("--")
			} else {
				b.WriteRune('-')
			}
		}
		prev = r
	}
	return "e2e-" + strings.Trim(b.String(), "-")
}

// CLI exposes the underlying CLI instance for the rare setup logic the
// declarative layer doesn't cover.
func (s *Scenario) CLI() *CLI { return s.cli }

// Project returns the compose project name the scenario runs under, e.g. to
// Defer the removal of an image the project built.
func (s *Scenario) Project() string { return s.project }

// Dir returns the project directory the scenario runs from — the temporary
// copy of testdata/<TestName>/ — for actions that exchange files with the
// host (e.g. cp). It is only valid for a scenario anchored to testdata.
func (s *Scenario) Dir() string {
	s.t.Helper()
	if s.file == "" {
		s.t.Fatal("Dir() called on a scenario with no testdata directory")
	}
	return filepath.Dir(s.file)
}

// anchorTestdata resolves the scenario's project files from
// testdata/<TestName>/ — the conventional anchor tying each test to its
// standalone, directly-runnable compose files. When the directory exists it
// is copied into a temporary directory (so a scenario can never mutate the
// committed files) and its compose.yaml becomes the scenario's compose file.
// Subtests map to nested directories, following t.Name().
// A scenario without a testdata directory runs without a -f flag.
func (s *Scenario) anchorTestdata() {
	s.t.Helper()
	src := filepath.Join("testdata", filepath.FromSlash(s.t.Name()))
	if _, err := os.Stat(src); os.IsNotExist(err) {
		return
	}
	dir := s.t.TempDir()
	if err := copyDir(src, dir); err != nil {
		s.t.Fatalf("failed to copy %s: %v", src, err)
	}
	file := filepath.Join(dir, "compose.yaml")
	if _, err := os.Stat(file); err != nil {
		s.t.Fatalf("%s exists but has no compose.yaml", src)
	}
	s.file = file
}

// copyDir recursively copies the content of src into dst.
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		// preserve the source mode so an executable testdata script stays
		// executable in the scenario's project directory
		return os.WriteFile(target, data, info.Mode())
	})
}

// Env sets environment variables applied to every subsequent step command
// (and interpolated in the compose model).
func (s *Scenario) Env(kv ...string) *Scenario {
	s.env = append(s.env, kv...)
	return s
}

// FromRemote switches the scenario's compose source to a remote reference
// handled by compose's remote loaders — a git URL or an oci:// artifact —
// with optional extra root flags (e.g. --insecure-registry) inserted before
// the subcommand on every subsequent step. Steps executed before the switch
// still run against the anchored testdata copy, which remains available
// through Dir() as the local content the remote was built from (a repository
// to commit, a project to publish).
func (s *Scenario) FromRemote(source string, rootFlags ...string) *Scenario {
	s.remote = source
	s.rootArgs = rootFlags
	return s
}

// FromFile switches the scenario's compose file to another file of the
// anchored project directory — for scenarios whose intent is a model
// migration: steps before the switch ran the initial model, steps after it
// run the migrated one, against the same project.
func (s *Scenario) FromFile(name string) *Scenario {
	s.t.Helper()
	if s.file == "" {
		s.t.Fatal("FromFile requires an anchored testdata directory")
	}
	file := filepath.Join(filepath.Dir(s.file), name)
	if _, err := os.Stat(file); err != nil {
		s.t.Fatalf("FromFile(%q): %v", name, err)
	}
	s.remote = ""
	s.rootArgs = nil
	s.file = file
	return s
}

// Requires skips the scenario unless every requirement is met by the target
// environment.
func (s *Scenario) Requires(reqs ...Requirement) *Scenario {
	s.t.Helper()
	for _, req := range reqs {
		if reason := req(s.t, s.cli); reason != "" {
			s.t.Skip(reason)
		}
	}
	return s
}

// Defer registers a best-effort cleanup action executed after the project is
// taken down, e.g. removing images the scenario pulled.
func (s *Scenario) Defer(actions ...Action) *Scenario {
	s.deferred = append(s.deferred, actions...)
	return s
}

// NonNativePlatform returns a linux platform different from the daemon's,
// for scenarios exercising platform-pinned services without emulation.
func (s *Scenario) NonNativePlatform() string {
	s.t.Helper()
	arch := s.cli.RunDockerCmd(s.t, "info", "--format", "{{.Architecture}}").Stdout()
	if strings.Contains(arch, "x86_64") {
		return "linux/arm64"
	}
	return "linux/amd64"
}

// Step runs an action and asserts the expected observables. The command must
// succeed unless the action is marked MayFail. On the first unmet
// expectation the scenario fails with a transcript and project diagnostics.
func (s *Scenario) Step(name string, action Action, checks ...Check) *Scenario {
	t := s.t
	t.Helper()
	cmd := s.command(action)
	t.Logf("step: %s — %s", name, strings.Join(cmd.Command, " "))

	var stops []func()
	for _, check := range checks {
		if check.observe != nil {
			stops = append(stops, check.observe(s))
		}
	}
	begin := time.Now()
	res := s.run(action, cmd)
	// measured before stopping observers: their drain time is not part of the command duration
	elapsed := time.Since(begin)
	for _, stop := range stops {
		stop()
	}
	rec := stepRecord{name: name, command: strings.Join(cmd.Command, " "), result: res, duration: elapsed}
	s.steps = append(s.steps, rec)

	if !action.mayFail && res.ExitCode != 0 {
		s.fail(fmt.Errorf("command exited with code %d", res.ExitCode))
	}

	s.snaps = append(s.snaps, s.snapshot())
	ctx := &CheckContext{
		scenario: s,
		result:   res,
		elapsed:  rec.duration,
		prev:     s.snaps[len(s.snaps)-2],
		curr:     s.snaps[len(s.snaps)-1],
	}
	for _, check := range checks {
		if err := check.fn(ctx); err != nil {
			s.fail(fmt.Errorf("expected %s: %w", check.name, err))
		}
	}
	return s
}

// run executes the command and waits for it. An action signaled on output
// gets an open standard input — a prompt waiting on it never sees EOF — and
// its signal as soon as the output shows the expected text.
func (s *Scenario) run(action Action, cmd icmd.Cmd) *icmd.Result {
	s.t.Helper()
	if action.signalOn == "" {
		return icmd.RunCmd(cmd)
	}
	if action.timeout == 0 {
		s.t.Fatal("SignaledOnOutput requires Within: a command that never prints the expected text would hang")
	}
	// held is the write end, kept open so the command never sees EOF on stdin.
	stdin, held, err := os.Pipe()
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		_ = held.Close()
	}()
	cmd.Stdin = stdin

	res := icmd.StartCmd(cmd)
	if res.Error != nil {
		return res
	}
	// poll.WaitOn fails the test without returning: signal the command then
	// too, as the docker CLI relays it to the compose plugin it runs.
	s.t.Cleanup(func() { _ = res.Cmd.Process.Signal(action.signal) })
	poll.WaitOn(s.t, func(poll.LogT) poll.Result {
		if strings.Contains(res.Combined(), action.signalOn) {
			return poll.Success()
		}
		return poll.Continue("waiting for %q in the output", action.signalOn)
	}, poll.WithDelay(20*time.Millisecond), poll.WithTimeout(action.timeout))
	time.Sleep(action.signalDelay)
	_ = res.Cmd.Process.Signal(action.signal)
	return icmd.WaitOnCmd(action.timeout, res)
}

// command materializes an action into a runnable command, layering scenario
// env then action env on top of the CLI environment.
func (s *Scenario) command(action Action) icmd.Cmd {
	s.t.Helper()
	var cmd icmd.Cmd
	switch action.kind {
	case kindCompose:
		args := []string{}
		file := s.file
		if s.remote != "" {
			file = s.remote
		}
		if file != "" && !action.noFile {
			args = append(args, "-f", file)
		}
		args = append(args, "--project-name", s.project)
		args = append(args, s.rootArgs...)
		args = append(args, action.args...)
		cmd = s.cli.NewDockerComposeCmd(s.t, args...)
	case kindDocker:
		cmd = s.cli.NewDockerCmd(s.t, action.args...)
	case kindComplete:
		args := []string{}
		file := s.file
		if s.remote != "" {
			file = s.remote
		}
		if file != "" {
			args = append(args, "-f", file)
		}
		args = append(args, action.args...)
		if composeStandaloneMode {
			cmd = s.cli.NewCmd(ComposeStandalonePath(s.t), append([]string{"__complete"}, args...)...)
		} else {
			cmd = s.cli.NewCmd(DockerExecutableName, append([]string{"__complete", "compose"}, args...)...)
		}
	}
	cmd.Env = append(cmd.Env, s.env...)
	cmd.Env = append(cmd.Env, action.env...)
	cmd.Timeout = action.timeout
	if action.stdin != "" {
		cmd.Stdin = strings.NewReader(action.stdin)
	}
	return cmd
}

// snapshot captures the current state of the project's containers.
// The containers are inspected in one batch; if that fails — helper
// containers (e.g. the ones running lifecycle hooks) carry the project label
// but can vanish between the listing and the inspect — each container is
// retried individually so one gone container does not blank the whole
// snapshot. Helpers are also excluded from the snapshot itself: a container
// belongs to a service if it is numbered as a replica or marked one-off.
func (s *Scenario) snapshot() snapshot {
	s.t.Helper()
	snap := snapshot{}
	ids := s.projectContainerIDs()
	if len(ids) == 0 {
		return snap
	}
	res := icmd.RunCmd(s.cli.NewDockerCmd(s.t, append([]string{"inspect"}, ids...)...))
	if res.ExitCode == 0 {
		s.collect(snap, res.Stdout())
	} else {
		for _, id := range ids {
			if res := icmd.RunCmd(s.cli.NewDockerCmd(s.t, "inspect", id)); res.ExitCode == 0 {
				s.collect(snap, res.Stdout())
			}
		}
	}
	for service := range snap {
		slices.SortFunc(snap[service], func(a, b containerState) int { return strings.Compare(a.Name, b.Name) })
	}
	return snap
}

// collect parses a docker inspect output into the snapshot, skipping helper
// containers (neither numbered as a replica nor one-off).
func (s *Scenario) collect(snap snapshot, inspectOutput string) {
	var containers []struct {
		ID    string `json:"Id"`
		Name  string `json:"Name"`
		State struct {
			Status    string `json:"Status"`
			ExitCode  int    `json:"ExitCode"`
			StartedAt string `json:"StartedAt"`
		} `json:"State"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal([]byte(inspectOutput), &containers); err != nil {
		return
	}
	for _, c := range containers {
		oneOff := c.Config.Labels["com.docker.compose.oneoff"] == "True"
		if !oneOff && c.Config.Labels["com.docker.compose.container-number"] == "" {
			continue
		}
		service := c.Config.Labels["com.docker.compose.service"]
		snap[service] = append(snap[service], containerState{
			ID:        c.ID,
			Name:      strings.TrimPrefix(c.Name, "/"),
			State:     c.State.Status,
			ExitCode:  c.State.ExitCode,
			StartedAt: c.State.StartedAt,
			OneOff:    oneOff,
			Labels:    c.Config.Labels,
		})
	}
}

func (s *Scenario) projectContainerIDs() []string {
	res := icmd.RunCmd(s.cli.NewDockerCmd(s.t, "ps", "-a", "--no-trunc",
		"--filter", "label=com.docker.compose.project="+s.project, "--format", "{{.ID}}"))
	if res.ExitCode != 0 || strings.TrimSpace(res.Stdout()) == "" {
		return nil
	}
	return Lines(res.Stdout())
}

// fail reports the scenario failure: intent, step transcript, output of the
// failing command, then live diagnostics (project state, engine events since
// the scenario started, container logs). Inline sections are truncated for
// readability; the full, untruncated material is written to an artifacts
// directory whose path opens the report.
func (s *Scenario) fail(reason error) {
	t := s.t
	t.Helper()

	live := s.snapshot()
	containersOut := s.diag("ps", "-a", "--no-trunc", "--filter", "label=com.docker.compose.project="+s.project)
	eventsOut := s.diag("events",
		"--since", s.start.Format(time.RFC3339Nano), "--until", time.Now().Format(time.RFC3339Nano),
		"--filter", "label=com.docker.compose.project="+s.project)
	artifacts := s.writeArtifacts(reason, live, containersOut, eventsOut)

	var b strings.Builder
	fmt.Fprintf(&b, "scenario failed: %s\n", s.intent)
	fmt.Fprintf(&b, "project: %s\n", s.project)
	if artifacts != "" {
		fmt.Fprintf(&b, "artifacts: %s (compose.yaml, full step outputs, events, logs)\n", artifacts)
	}
	if os.Getenv("E2E_KEEP_FAILED") == "" {
		fmt.Fprintf(&b, "hint: rerun with E2E_KEEP_FAILED=1 to keep the project alive for inspection\n")
	}
	fmt.Fprintf(&b, "\ntranscript:\n")
	for i, step := range s.steps {
		mark := "✓"
		if i == len(s.steps)-1 {
			mark = "✗"
		}
		fmt.Fprintf(&b, "  %s %s — %s (exit %d, %s)\n", mark, step.name, step.command, step.result.ExitCode, step.duration.Round(time.Millisecond))
	}
	last := s.steps[len(s.steps)-1]
	fmt.Fprintf(&b, "\nfailure: %v\n\n--- output of failing step\n%s\n", reason, truncate(last.result.Combined(), 4000))

	fmt.Fprintf(&b, "\n--- project containers\n%s\n", truncate(containersOut, 2000))
	fmt.Fprintf(&b, "\n--- engine events since scenario start\n%s\n", truncate(eventsOut, 2000))
	for _, containers := range live {
		for _, c := range containers {
			fmt.Fprintf(&b, "\n--- logs %s\n%s\n", c.Name, truncate(s.diag("logs", "--tail", "30", c.ID), 2000))
		}
	}
	t.Fatal(b.String())
}

// writeArtifacts dumps the untruncated failure material to a stable directory
// (one per project, overwritten on each run) so a failure can be diagnosed —
// by a human or a coding agent — without re-running the scenario: the compose
// model, each step's full command and output, the project containers, the
// engine events, every container's full logs and the per-step state
// snapshots. Returns the directory path, or "" if it could not be written.
func (s *Scenario) writeArtifacts(reason error, live snapshot, containersOut, eventsOut string) string {
	dir := filepath.Join(os.TempDir(), "compose-e2e-artifacts", s.project)
	if err := os.RemoveAll(dir); err != nil {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	write := func(name, content string) {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}

	if s.file != "" {
		if data, err := os.ReadFile(s.file); err == nil {
			write("compose.yaml", string(data))
		}
	}
	write("failure.txt", fmt.Sprintf("scenario: %s\nproject: %s\nfailure: %v\n", s.intent, s.project, reason))
	for i, step := range s.steps {
		write(fmt.Sprintf("step-%02d-%s.txt", i+1, slugify(step.name)),
			fmt.Sprintf("step: %s\ncommand: %s\nexit code: %d\nduration: %s\n\n%s",
				step.name, step.command, step.result.ExitCode, step.duration.Round(time.Millisecond), step.result.Combined()))
	}
	write("containers.txt", containersOut)
	write("events.txt", eventsOut)
	for _, containers := range live {
		for _, c := range containers {
			write("logs-"+c.Name+".txt", s.diag("logs", c.ID))
		}
	}
	if data, err := json.MarshalIndent(s.snaps, "", "  "); err == nil {
		write("snapshots.json", string(data))
	}
	return dir
}

// slugify turns a free-form step name into a safe file-name fragment.
func slugify(name string) string {
	var b strings.Builder
	pendingDash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if pendingDash && b.Len() > 0 {
				b.WriteRune('-')
			}
			pendingDash = false
			b.WriteRune(r)
		} else {
			pendingDash = true
		}
	}
	return b.String()
}

func (s *Scenario) diag(args ...string) string {
	res := icmd.RunCmd(s.cli.NewDockerCmd(s.t, args...))
	return strings.TrimSpace(res.Combined())
}

func truncate(out string, limit int) string {
	if len(out) <= limit {
		return out
	}
	return out[:limit] + fmt.Sprintf("\n… (%d more bytes)", len(out)-limit)
}

// ---------- Actions ----------

type actionKind int

const (
	kindCompose actionKind = iota
	kindDocker
	kindComplete
)

// Action is a command a step executes: a compose command run against the
// scenario's project, a raw docker command, or a completion request.
type Action struct {
	kind    actionKind
	args    []string
	env     []string
	stdin   string
	mayFail bool
	timeout time.Duration
	noFile  bool

	signal      os.Signal
	signalOn    string
	signalDelay time.Duration
}

// ComposeCmd runs `docker compose <args>` against the scenario's compose
// file and project name.
func ComposeCmd(args ...string) Action {
	return Action{kind: kindCompose, args: args}
}

// DockerCmd runs a raw `docker <args>` command.
func DockerCmd(args ...string) Action {
	return Action{kind: kindDocker, args: args}
}

// CompleteCmd runs the shell-completion entry point of the compose CLI, in
// plugin or standalone form, for the command line `compose -f <file> <args>`:
// the last argument is the word being completed, empty to list every candidate.
// Only the scenario's compose source (its file, or its remote after FromRemote)
// is passed along, not its root arguments or project name.
func CompleteCmd(args ...string) Action {
	return Action{kind: kindComplete, args: args}
}

// WithEnv adds environment variables to this action only.
func (a Action) WithEnv(kv ...string) Action {
	a.env = append(slices.Clone(a.env), kv...)
	return a
}

// MayFail marks the action as best-effort: a non-zero exit does not fail the
// scenario (e.g. removing an image that may not exist).
func (a Action) MayFail() Action {
	a.mayFail = true
	return a
}

// WithoutComposeFile runs the compose command against the project name alone,
// without the scenario's compose file: what `docker compose -p NAME down` does
// once the file is gone, and the project is only known from its containers.
func (a Action) WithoutComposeFile() Action {
	a.noFile = true
	return a
}

// WithStdin feeds the command's standard input, e.g. to answer an interactive
// prompt ("n\n").
func (a Action) WithStdin(input string) Action {
	a.stdin = input
	return a
}

// Within bounds the command's execution time, for blocking commands whose
// termination is itself the expectation (e.g. `up --wait` on a service that
// must become healthy). Exceeding the timeout kills the command and fails the
// step.
func (a Action) Within(timeout time.Duration) Action {
	a.timeout = timeout
	return a
}

// SignaledOnOutput holds the command's standard input open and sends it sig as
// soon as its output contains text, e.g. to terminate an interactive prompt the
// way `timeout` does. It requires Within, which bounds a command that ignores
// the signal.
func (a Action) SignaledOnOutput(sig os.Signal, text string) Action {
	a.signal = sig
	a.signalOn = text
	return a
}

// SignalAfter delays the signal of SignaledOnOutput by d once the text appeared,
// for an output that comes before the operation to interrupt: the progress of a
// recreate says it started when it creates the replacement, not when it stops
// the old container.
func (a Action) SignalAfter(d time.Duration) Action {
	a.signalDelay = d
	return a
}

// ---------- Requirements ----------

// Requirement checks an environment prerequisite; it returns a non-empty
// skip reason when the requirement is not met.
type Requirement func(t testing.TB, c *CLI) string

// ContainerdImageStore requires the daemon to use the containerd image store.
func ContainerdImageStore(t testing.TB, c *CLI) string {
	t.Helper()
	res := c.RunDockerCmd(t, "info", "-f", "{{json .DriverStatus}}")
	if !strings.Contains(res.Stdout(), "io.containerd.snapshotter.v1") {
		return "daemon is not using the containerd image store"
	}
	return ""
}

// EngineAPIVersionAtLeast requires the API version Compose negotiates with the
// daemon to be at least the given one, e.g. "1.57".
func EngineAPIVersionAtLeast(version string) Requirement {
	return func(t testing.TB, c *CLI) string {
		t.Helper()
		if v := engineAPIVersion(t, c); versions.LessThan(v, version) {
			return fmt.Sprintf("engine API version %s < %s", v, version)
		}
		return ""
	}
}

// EngineAPIVersionBelow requires the API version Compose negotiates with the
// daemon to be older than the given one, for scenarios pinning the behavior of
// Compose on an engine that lacks a feature.
func EngineAPIVersionBelow(version string) Requirement {
	return func(t testing.TB, c *CLI) string {
		t.Helper()
		if v := engineAPIVersion(t, c); !versions.LessThan(v, version) {
			return fmt.Sprintf("engine API version %s >= %s", v, version)
		}
		return ""
	}
}

// engineAPIVersion returns the API version Compose negotiates with the daemon:
// the daemon's, capped at what the client library Compose is built with
// supports.
func engineAPIVersion(t testing.TB, c *CLI) string {
	t.Helper()
	v := strings.TrimSpace(c.RunDockerCmd(t, "version", "-f", "{{.Server.APIVersion}}").Stdout())
	if versions.LessThan(client.MaxAPIVersion, v) {
		return client.MaxAPIVersion
	}
	return v
}

// BuildxVersionAtLeast requires the buildx plugin to be at least the given
// version, e.g. "0.31.0".
func BuildxVersionAtLeast(version string) Requirement {
	return func(t testing.TB, c *CLI) string {
		t.Helper()
		res := c.RunDockerOrExitError(t, "buildx", "version")
		fields := strings.Fields(res.Stdout())
		if res.ExitCode != 0 || len(fields) < 2 {
			return "buildx plugin is not available"
		}
		if v := strings.TrimPrefix(fields[1], "v"); versions.LessThan(v, version) {
			return fmt.Sprintf("buildx version %s < %s", v, version)
		}
		return ""
	}
}

// BuildKitVersionAtLeast requires the BuildKit of the current builder to be at
// least the given version, e.g. "0.26.0".
func BuildKitVersionAtLeast(version string) Requirement {
	return func(t testing.TB, c *CLI) string {
		t.Helper()
		found, reason := builderBuildKitVersions(t, c)
		if reason != "" {
			return reason
		}
		for _, v := range found {
			if versions.LessThan(strings.TrimPrefix(v, "v"), version) {
				return fmt.Sprintf("BuildKit version %s < %s", v, version)
			}
		}
		return ""
	}
}

// BuildKitVersionBelow requires the BuildKit of the current builder to be older
// than the given version, e.g. "0.26.0".
func BuildKitVersionBelow(version string) Requirement {
	return func(t testing.TB, c *CLI) string {
		t.Helper()
		found, reason := builderBuildKitVersions(t, c)
		if reason != "" {
			return reason
		}
		for _, v := range found {
			if versions.LessThan(strings.TrimPrefix(v, "v"), version) {
				return ""
			}
		}
		return fmt.Sprintf("BuildKit versions %v >= %s", found, version)
	}
}

func builderBuildKitVersions(t testing.TB, c *CLI) ([]string, string) {
	t.Helper()
	res := c.RunDockerOrExitError(t, "buildx", "inspect", "--bootstrap")
	found := build.BuildKitVersions(res.Stdout())
	if res.ExitCode != 0 || len(found) == 0 {
		return nil, "BuildKit version of the builder is not available"
	}
	return found, ""
}

// EngineVersionAtLeast requires a minimum daemon major version.
func EngineVersionAtLeast(major int) Requirement {
	return func(t testing.TB, c *CLI) string {
		t.Helper()
		version := c.RunDockerCmd(t, "version", "-f", "{{.Server.Version}}").Combined()
		before, _, _ := strings.Cut(strings.TrimSpace(version), ".")
		if v, err := strconv.Atoi(before); err == nil && v < major {
			return fmt.Sprintf("engine version %s < %d", strings.TrimSpace(version), major)
		}
		return ""
	}
}
