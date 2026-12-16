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

// Package sdk implements client.Client on the public Compose SDK (pkg/api)
// and, for the few things the SDK does not expose, the Engine API — the same
// data sources the existing commands use.
package sdk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/compose-spec/compose-go/v2/errdefs"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
	mobyclient "github.com/moby/moby/client"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/compose"
)

// Engine is the part of the Docker Engine API the TUI needs on top of the SDK
// (gap G2: health probe log, OOM state; G13: connectivity).
type Engine interface {
	Ping(ctx context.Context, options mobyclient.PingOptions) (mobyclient.PingResult, error)
	ContainerInspect(ctx context.Context, containerID string, options mobyclient.ContainerInspectOptions) (mobyclient.ContainerInspectResult, error)
	ContainerStats(ctx context.Context, containerID string, options mobyclient.ContainerStatsOptions) (mobyclient.ContainerStatsResult, error)
	ServerVersion(ctx context.Context, options mobyclient.ServerVersionOptions) (mobyclient.ServerVersionResult, error)
}

// Config wires the SDK client to its host command.
type Config struct {
	// NewService builds an api.Compose; extra options (event processor,
	// prompt, streams) come last so that they override the host's.
	NewService func(extra ...compose.Option) (api.Compose, error)
	Engine     Engine
	// ResolveProject resolves the working directory project the way every
	// other command does (-f, -p, .env, COMPOSE_*): the adapter owns it.
	ResolveProject func(ctx context.Context) (*types.Project, string, error)
	ContextName    string
	// Cwd is the working directory, used to name a project whose file is broken.
	Cwd  string
	Host string
	// Version is this Compose's version for display (the one `docker compose version` prints).
	Version string
	// Self is the command that runs this compose (the binary itself when
	// standalone, `docker compose` as a plugin); empty means `docker compose`.
	Self []string
}

// Client is the SDK-backed client.Client.
type Client struct {
	cfg  Config
	read api.Compose // long-lived, for the read-only calls

	mu            sync.Mutex
	models        map[string]modelAt
	runs          map[string]*client.JobRun // last run of each job started here, by project/job
	cpu           map[string]cpuSample      // previous stats sample of each container, for the CPU delta
	serverVersion string                    // the engine's version, learned by the first Ping
}

// modelAt is a loaded project model and when it was loaded: the compose file
// is edited all the time in the inner loop, so the cache is short-lived.
type modelAt struct {
	p  *types.Project
	at time.Time
	sk string // the global settings the model was loaded with
}

const modelTTL = 5 * time.Second

// New builds the client.
func New(cfg Config) (*Client, error) {
	svc, err := cfg.NewService(compose.WithStreams(io.Discard, io.Discard, nil), compose.WithMaxConcurrency(8))
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, read: svc, models: map[string]modelAt{}, runs: map[string]*client.JobRun{}, cpu: map[string]cpuSample{}}, nil
}

var _ client.Client = (*Client)(nil)

// Env implements client.Client.
func (c *Client) Env() client.Env {
	c.mu.Lock()
	defer c.mu.Unlock()
	return client.Env{Context: c.cfg.ContextName, Host: c.cfg.Host, ComposeVersion: c.cfg.Version, ServerVersion: c.serverVersion}
}

// Ping implements client.Client.
func (c *Client) Ping(ctx context.Context) error {
	if _, err := c.cfg.Engine.Ping(ctx, mobyclient.PingOptions{}); err != nil {
		return err
	}
	c.mu.Lock()
	known := c.serverVersion != ""
	c.mu.Unlock()
	if !known { // until it is known, best effort, bounded: the header shows it
		vctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if v, err := c.cfg.Engine.ServerVersion(vctx, mobyclient.ServerVersionOptions{}); err == nil {
			c.mu.Lock()
			c.serverVersion = v.Version
			c.mu.Unlock()
		}
	}
	return nil
}

// Projects implements client.Client.
func (c *Client) Projects(ctx context.Context) ([]client.ProjectSummary, error) {
	stacks, err := c.read.List(ctx, api.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	out := make([]client.ProjectSummary, 0, len(stacks))
	for _, s := range stacks {
		running, stopped := parseStatus(s.Status)
		files := splitFiles(s.ConfigFiles)
		dir := ""
		if len(files) > 0 {
			dir = filepath.Dir(files[0])
		}
		out = append(out, client.ProjectSummary{
			Ref:     client.Ref{Name: s.Name, WorkingDir: dir, ConfigFiles: files},
			Status:  s.Status,
			Running: running,
			Stopped: stopped,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Ref.Name < out[j].Ref.Name })
	return out, nil
}

// parseStatus reads "running(3), exited(1)".
func parseStatus(s string) (running, stopped int) {
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		open := strings.IndexByte(part, '(')
		if open < 0 || !strings.HasSuffix(part, ")") {
			continue
		}
		n, err := strconv.Atoi(part[open+1 : len(part)-1])
		if err != nil {
			continue
		}
		switch part[:open] {
		case "running":
			running += n
		default:
			stopped += n
		}
	}
	return running, stopped
}

func splitFiles(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func refOf(p *types.Project) client.Ref {
	return client.Ref{Name: p.Name, WorkingDir: p.WorkingDir, ConfigFiles: slices.Clone(p.ComposeFiles)}
}

// Resolve implements client.Client. A missing or broken compose file in the
// working directory is not an error: the TUI opens on the project list.
func (c *Client) Resolve(ctx context.Context) (*client.Ref, error) {
	if c.cfg.ResolveProject == nil {
		return nil, nil
	}
	project, name, err := c.cfg.ResolveProject(ctx)
	if err != nil {
		if errdefs.IsNotFoundError(err) || c.cfg.Cwd == "" {
			return nil, nil // no compose file here: the list is all there is to show
		}
		// a compose file is there but cannot be loaded: keep the project, with the reason
		return &client.Ref{Name: loader.NormalizeProjectName(filepath.Base(c.cfg.Cwd)), WorkingDir: c.cfg.Cwd, Problem: err.Error()}, nil
	}
	if project != nil {
		c.remember(project)
		ref := refOf(project)
		return &ref, nil
	}
	if name != "" {
		return &client.Ref{Name: name}, nil
	}
	return nil, nil
}

// latestModTime is the newest modification time among files (zero if none can be read).
func latestModTime(files []string) time.Time {
	var latest time.Time
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(latest) {
			latest = fi.ModTime()
		}
	}
	return latest
}

func (c *Client) remember(p *types.Project, settings ...client.Settings) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sk := ""
	if len(settings) > 0 {
		sk = settingsKey(settings[0])
	}
	c.models[p.Name] = modelAt{p: p, at: time.Now(), sk: sk}
}

// settingsKey identifies the settings that change how a model loads.
func settingsKey(s client.Settings) string {
	if len(s.Profiles) == 0 && len(s.EnvFiles) == 0 && !s.Compatibility && !s.AllResources {
		return ""
	}
	return strings.Join(s.Profiles, ",") + "|" + strings.Join(s.EnvFiles, ",") + "|" + strconv.FormatBool(s.Compatibility) + strconv.FormatBool(s.AllResources)
}

// Open implements client.Client.
func (c *Client) Open(ctx context.Context, paths []string) (client.Ref, error) {
	if len(paths) == 0 {
		return client.Ref{}, errors.New("no compose file given")
	}
	project, err := c.read.LoadProject(ctx, api.ProjectLoadOptions{
		ConfigPaths: paths,
		WorkingDir:  filepath.Dir(paths[0]),
	})
	if err != nil {
		return client.Ref{}, err
	}
	c.remember(project)
	return refOf(project), nil
}

// model returns the loaded model of ref, loading it on first use. It is nil
// in label-only mode.
func (c *Client) model(ctx context.Context, ref client.Ref, fresh bool) (*types.Project, error) {
	c.mu.Lock()
	cached := c.models[ref.Name]
	c.mu.Unlock()
	if !ref.HasModel() {
		return cached.p, nil
	}
	sk := settingsKey(ref.Settings)
	if cached.p != nil && cached.sk != sk {
		fresh, cached.p = true, nil // loaded with other profiles or env files: not this model
	}
	if cached.p != nil && !fresh && time.Since(cached.at) < modelTTL {
		return cached.p, nil
	}
	p, err := c.read.LoadProject(ctx, api.ProjectLoadOptions{
		ProjectName:   ref.Name,
		ConfigPaths:   ref.ConfigFiles,
		WorkingDir:    ref.WorkingDir,
		Profiles:      ref.Settings.Profiles,
		EnvFiles:      ref.Settings.EnvFiles,
		Compatibility: ref.Settings.Compatibility,
		All:           ref.Settings.AllResources,
	})
	if err != nil {
		if cached.p != nil && !fresh {
			return cached.p, err // keep the last good model while the file is being edited, and say so
		}
		return nil, err
	}
	c.remember(p, ref.Settings)
	return p, nil
}

// Snapshot implements client.Client.
func (c *Client) Snapshot(ctx context.Context, ref client.Ref) (client.Snapshot, error) {
	if ref.Problem != "" && c.cfg.ResolveProject != nil && ref.WorkingDir == c.cfg.Cwd {
		// the file was broken when the project was opened: it may have been fixed since
		if project, _, err := c.cfg.ResolveProject(ctx); err == nil && project != nil {
			c.remember(project)
			settings := ref.Settings
			ref = refOf(project)
			ref.Settings = settings
		}
	}
	snap := client.Snapshot{Ref: ref, Taken: time.Now(), ConfigModTime: latestModTime(ref.ConfigFiles)}
	model, err := c.model(ctx, ref, false)
	if err != nil {
		snap.LoadErr = err.Error()
	} else if ref.Problem != "" {
		snap.LoadErr = ref.Problem
	}
	boxes, err := c.read.Ps(ctx, ref.Name, api.PsOptions{All: true})
	if err != nil {
		return snap, err
	}
	snap.Loaded = model != nil
	byService := map[string][]client.Container{}
	for _, b := range boxes {
		if b.Labels[api.OneoffLabel] == "True" {
			snap.OneOffs++
			continue
		}
		byService[b.Service] = append(byService[b.Service], containerOf(b))
	}
	var names []string
	if model != nil {
		names = model.ServiceNames()
	}
	for name := range byService {
		if !slices.Contains(names, name) {
			names = append(names, name) // orphan or label-only
		}
	}
	sortServices(names, fileOrder(ref.ConfigFiles))
	for _, name := range names {
		svc := client.Service{Name: name, Containers: byService[name]}
		sort.Slice(svc.Containers, func(i, j int) bool { return svc.Containers[i].Number < svc.Containers[j].Number })
		if model != nil {
			if cfg, ok := model.Services[name]; ok {
				fillFromModel(&svc, cfg)
			} else if cfg, ok := model.DisabledServices[name]; ok {
				// a profile keeps it out of the model: not an orphan, and its containers keep their state
				fillFromModel(&svc, cfg)
				svc.Profiles = slices.Clone(cfg.Profiles)
			} else {
				svc.Orphan = true // containers of a service that is no longer in the file
			}
		}
		snap.Services = append(snap.Services, svc)
	}
	markOneShots(snap.Services)
	if model != nil {
		snap.Volumes, snap.Networks = ownedResources(model)
		snap.Services = append(snap.Services, disabledServices(model, byService)...)
		snap.Services = append(snap.Services, c.jobServices(ref.Name, model)...)
	}
	return snap, nil
}

// ownedResources are the volumes and networks a down removes: those the project
// declares and does not take from outside (external ones are never removed).
func ownedResources(model *types.Project) (volumes, networks []string) {
	for key, v := range model.Volumes {
		if !v.External {
			volumes = append(volumes, orName(v.Name, key))
		}
	}
	for key, n := range model.Networks {
		if !n.External {
			networks = append(networks, orName(n.Name, key))
		}
	}
	slices.Sort(volumes)
	slices.Sort(networks)
	return volumes, networks
}

func orName(name, key string) string {
	if name != "" {
		return name
	}
	return key
}

// disabledServices lists the services a profile keeps out of the model, so that
// the TUI can show them (dim) instead of pretending they do not exist.
func disabledServices(model *types.Project, listed map[string][]client.Container) []client.Service {
	names := model.DisabledServiceNames()
	out := make([]client.Service, 0, len(names))
	for _, name := range names {
		if _, ok := listed[name]; ok {
			continue // it has containers: Snapshot lists it with them
		}
		cfg := model.DisabledServices[name]
		out = append(out, client.Service{Name: name, Image: cfg.Image, Built: cfg.Build != nil, Disabled: true, Profiles: slices.Clone(cfg.Profiles)})
	}
	return out
}

// jobServices lists the declared jobs (gap G20: Compose keeps no history of
// their runs, the last run is the one started from this TUI).
func (c *Client) jobServices(project string, model *types.Project) []client.Service {
	jobs := model.AllJobs()
	names := slices.Sorted(maps.Keys(jobs))
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]client.Service, 0, len(names))
	for _, name := range names {
		svc := client.Service{Name: name, Job: true, Schedule: scheduleOf(jobs[name]), Image: jobs[name].Image}
		if r := c.runs[project+"/"+name]; r != nil {
			cp := *r
			svc.JobRun = &cp
		}
		out = append(out, svc)
	}
	return out
}

func scheduleOf(j types.JobConfig) string {
	if j.Triggers == nil || len(j.Triggers.Schedule) == 0 {
		return "manual"
	}
	var crons []string
	for _, s := range j.Triggers.Schedule {
		crons = append(crons, s.Cron)
	}
	return strings.Join(crons, ", ")
}

// RunJob implements client.Client with `docker compose run --rm -T <job>`:
// the same entry point as the CLI (G21: materializing a job as a service is
// not available to SDK callers).
func (c *Client) RunJob(ctx context.Context, ref client.Ref, name string, sink func(client.LogLine)) (int, error) {
	key := ref.Name + "/" + name
	run := &client.JobRun{Running: true, Started: time.Now()}
	c.mu.Lock()
	c.runs[key] = run
	c.mu.Unlock()
	finish := func(code int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.runs[key] = &client.JobRun{ExitCode: code, Started: run.Started, Ended: time.Now()}
	}
	act := client.Action{Command: "run", Flags: []client.FlagValue{{Name: "rm"}, {Name: "no-tty"}}, Services: []string{name}}
	code, err := c.runCLI(ctx, c.command(ctx, ref, act), name, sink)
	finish(code)
	return code, err
}

// markOneShots flags the services another one waits to complete (jobs of the stack).
func markOneShots(svcs []client.Service) {
	waited := map[string]bool{}
	for _, s := range svcs {
		for _, d := range s.DependsOn {
			if d.Condition == types.ServiceConditionCompletedSuccessfully {
				waited[d.Service] = true
			}
		}
	}
	for i := range svcs {
		svcs[i].OneShot = waited[svcs[i].Name]
	}
}

func fillFromModel(svc *client.Service, cfg types.ServiceConfig) {
	svc.Image = cfg.Image
	svc.Built = cfg.Build != nil
	svc.Desired = cfg.GetScale()
	if cfg.HealthCheck != nil && !cfg.HealthCheck.Disable && len(cfg.HealthCheck.Test) > 0 {
		test := cfg.HealthCheck.Test
		if len(test) > 1 && (test[0] == "CMD-SHELL" || test[0] == "CMD") {
			test = test[1:]
		}
		svc.Healthcheck = strings.Join(test, " ")
	}
	for dep, d := range cfg.DependsOn {
		svc.DependsOn = append(svc.DependsOn, client.Dependency{Service: dep, Condition: d.Condition, Required: d.Required})
	}
	sort.Slice(svc.DependsOn, func(i, j int) bool { return svc.DependsOn[i].Service < svc.DependsOn[j].Service })
	if cfg.Develop != nil {
		for _, w := range cfg.Develop.Watch {
			svc.Watch = append(svc.Watch, client.WatchRule{Action: string(w.Action), Path: w.Path, Target: w.Target})
		}
	}
}

func containerOf(b api.ContainerSummary) client.Container {
	n, _ := strconv.Atoi(b.Labels[api.ContainerNumberLabel])
	out := client.Container{
		ID: b.ID, Name: b.Name, Number: n, Status: b.Status, ExitCode: b.ExitCode,
		Created: time.Unix(b.Created, 0), State: stateOf(b),
	}
	for _, p := range b.Publishers {
		if p.PublishedPort != 0 {
			out.Ports = append(out.Ports, client.Port{Host: p.URL, Public: p.PublishedPort, Target: p.TargetPort, Proto: p.Protocol})
		}
	}
	return out
}

func stateOf(b api.ContainerSummary) client.State {
	switch b.State {
	case container.StateRunning:
		switch b.Health {
		case container.Healthy:
			return client.StateHealthy
		case container.Unhealthy:
			return client.StateUnhealthy
		case container.Starting:
			return client.StateStarting
		}
		return client.StateRunning
	case container.StateRestarting:
		return client.StateRestarting
	case container.StatePaused:
		return client.StatePaused
	case container.StateCreated:
		return client.StateStarting
	case container.StateExited:
		// 143 is a clean SIGTERM stop (`compose stop`, `down`): not a failure
		if b.ExitCode != 0 && b.ExitCode != 143 {
			return client.StateFailed
		}
		return client.StateExited
	case container.StateDead, container.StateRemoving:
		return client.StateFailed
	}
	return client.StateNotCreated
}

// Events implements client.Client. It re-subscribes when the stream ends
// (gap G10), resuming from the last event seen.
func (c *Client) Events(ctx context.Context, ref client.Ref, since time.Time, sink func(client.Event)) error {
	last := since
	for ctx.Err() == nil {
		opts := api.EventsOptions{Consumer: func(e api.Event) error {
			if e.Timestamp.After(last) {
				last = e.Timestamp
			}
			sink(client.Event{Time: e.Timestamp, Service: e.Service, Container: e.Container, Action: e.Status, ExitCode: e.Attributes["exitCode"]})
			return nil
		}}
		if !last.IsZero() {
			opts.Since = unixTime(last.Add(time.Nanosecond))
		}
		_ = c.read.Events(ctx, ref.Name, opts)
		if !sleep(ctx, 2*time.Second) {
			break
		}
	}
	return nil
}

func unixTime(t time.Time) string {
	return strconv.FormatInt(t.Unix(), 10) + "." + fmt.Sprintf("%09d", t.Nanosecond())
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// logState remembers the newest line seen per container. The SDK calls the
// consumer from one goroutine per container, hence the lock.
type logState struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (s *logState) seen(name string, ts time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.last[name]; ok && !ts.After(l) {
		return true
	}
	s.last[name] = ts
	return false
}

// resume is where a re-armed stream starts: the oldest "last" of the
// containers, so that a slow one loses nothing (seen drops the repeats).
func (s *logState) resume() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out time.Time
	for _, t := range s.last {
		if out.IsZero() || t.Before(out) {
			out = t
		}
	}
	return out
}

type logSink struct {
	sink  func(client.LogLine)
	state *logState
}

func (l logSink) line(name, msg string, stderr bool) {
	ts, text := splitTimestamp(msg)
	if l.state.seen(name, ts) {
		return
	}
	l.sink(client.LogLine{Time: ts, Service: serviceOf(name), Replica: name, Text: text, Stderr: stderr})
}

func (l logSink) Log(name, msg string) { l.line(name, msg, false) }
func (l logSink) Err(name, msg string) { l.line(name, msg, true) }
func (l logSink) Status(name, msg string) {
	l.sink(client.LogLine{Time: time.Now(), Service: serviceOf(name), Replica: name, Text: msg, Note: true})
}

// serviceOf strips the replica number from "api-1".
func serviceOf(name string) string {
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		if _, err := strconv.Atoi(name[i+1:]); err == nil {
			return name[:i]
		}
	}
	return name
}

// splitTimestamp separates the RFC3339Nano prefix `--timestamps` adds.
func splitTimestamp(msg string) (time.Time, string) {
	if i := strings.IndexByte(msg, ' '); i > 20 {
		if t, err := time.Parse(time.RFC3339Nano, msg[:i]); err == nil {
			return t.Local(), msg[i+1:]
		}
	}
	return time.Now(), msg
}

// Logs implements client.Client. The SDK stream ends by itself when no
// container is left to follow (gap G5): it is re-armed with a growing delay.
func (c *Client) Logs(ctx context.Context, ref client.Ref, opts client.LogsOpts, sink func(client.LogLine)) error {
	state := &logState{last: map[string]time.Time{}}
	tail := "200"
	if opts.Tail > 0 {
		tail = strconv.Itoa(opts.Tail)
	}
	delay := time.Second
	for ctx.Err() == nil {
		lo := api.LogOptions{Follow: true, Timestamps: true, Tail: tail}
		if from := state.resume(); !from.IsZero() {
			lo.Tail, lo.Since = "all", unixTime(from)
		} else if !opts.Since.IsZero() {
			lo.Since = unixTime(opts.Since)
		}
		_ = c.read.Logs(ctx, ref.Name, logSink{sink: sink, state: state}, lo)
		if !sleep(ctx, delay) {
			break
		}
		delay = min(delay*2, 10*time.Second)
	}
	return nil
}

type opProcessor struct{ sink func(client.OpUpdate) }

func (opProcessor) Start(context.Context, string) {}
func (opProcessor) Done(string, bool)             {}
func (p opProcessor) On(events ...api.Resource) {
	for _, e := range events {
		st := "working"
		switch e.Status {
		case api.Done:
			st = "done"
		case api.Warning:
			st = "warning"
		case api.Error:
			st = "error"
		}
		p.sink(client.OpUpdate{Resource: e.ID, Text: e.Text, Status: st, Percent: e.Percent})
	}
}

func alwaysYes(context.Context, string, bool) (bool, error) { return true, nil }

// newOpService gives each operation its own api.Compose, because
// EventProcessor.On carries no operation identity (gap G4).
func (c *Client) newOpService(sink func(client.OpUpdate)) (api.Compose, error) {
	return c.cfg.NewService(
		compose.WithEventProcessor(opProcessor{sink: sink}),
		compose.WithPrompt(alwaysYes), // the TUI confirmed already
		compose.WithStreams(io.Discard, io.Discard, nil),
		compose.WithMaxConcurrency(8),
	)
}

// Run implements client.Client.
func (c *Client) Run(ctx context.Context, ref client.Ref, act client.Action, sink func(client.OpUpdate)) error {
	svc, err := c.newOpService(sink)
	if err != nil {
		return err
	}
	needModel := slices.Contains([]client.OpKind{client.OpUp, client.OpBuild, client.OpRecreate, client.OpPull}, act.Kind)
	var project *types.Project
	if needModel {
		if project, err = c.model(ctx, ref, true); err != nil {
			return err
		}
		if ref.Problem != "" {
			return fmt.Errorf("the compose file is invalid, fix it first: %s", firstLine(ref.Problem))
		}
		if project == nil {
			return errors.New("compose file not found — label-only mode: open the project's compose file to " + string(act.Kind))
		}
		if len(act.Services) > 0 {
			var selectOpts []types.DependencyOption
			if act.Kind == client.OpPull {
				selectOpts = append(selectOpts, types.IgnoreDependencies) // like `compose pull svc`
			}
			if project, err = project.WithSelectedServices(act.Services, selectOpts...); err != nil {
				return err
			}
		}
	}
	return dispatch(ctx, svc, ref, project, act, sink)
}

// lineWriter turns what the builder prints into operation updates.
type lineWriter struct {
	mu   sync.Mutex // the builder may write from several goroutines
	sink func(client.OpUpdate)
	buf  []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimSpace(string(w.buf[:i])); line != "" {
			w.sink(client.OpUpdate{Resource: "build", Text: line, Status: "working"})
		}
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

// withPolicies applies the --pull and --build choices of an up to a copy of
// the model, the way cmd/compose's createOptions.Apply does (gap G8): the
// cached model is shared with the next operation and is never modified.
func withPolicies(project *types.Project, act client.Action) *types.Project {
	cp := *project
	cp.Services = maps.Clone(project.Services)
	if act.Pull != client.PullDefault {
		for name, s := range cp.Services {
			s.PullPolicy = string(act.Pull)
			cp.Services[name] = s
		}
	}
	if act.BuildsAlways() {
		for name, s := range cp.Services {
			if s.Build != nil {
				s.PullPolicy = types.PullPolicyBuild
				cp.Services[name] = s
			}
		}
	}
	return &cp
}

func dispatch(ctx context.Context, svc api.Compose, ref client.Ref, project *types.Project, act client.Action, sink func(client.OpUpdate)) error {
	switch act.Kind {
	case client.OpUp, client.OpBuild, client.OpRecreate:
		create := api.CreateOptions{Services: act.Services, Recreate: api.RecreateDiverged, RecreateDependencies: api.RecreateDiverged, Inherit: true}
		// like `docker compose up`: images that are missing are built (deps included)
		if act.Build != client.BuildNever {
			create.Build = &api.BuildOptions{Services: project.ServiceNames(), Deps: true, Progress: "plain", Out: &lineWriter{sink: sink}}
		}
		project = withPolicies(project, act)
		if act.Kind == client.OpRecreate {
			create.Recreate = api.RecreateForce
		}
		return svc.Up(ctx, project, api.UpOptions{Create: create, Start: api.StartOptions{Project: project, Services: act.Services, Wait: false}})
	case client.OpDown:
		opts := api.DownOptions{RemoveOrphans: act.Orphans, Volumes: act.Volumes, Services: act.Services}
		if act.Images {
			opts.Images = api.ImagePruneAll
		}
		return svc.Down(ctx, ref.Name, opts)
	case client.OpRestart:
		return svc.Restart(ctx, ref.Name, api.RestartOptions{Services: act.Services})
	case client.OpStop:
		return svc.Stop(ctx, ref.Name, api.StopOptions{Services: act.Services})
	case client.OpStart:
		return svc.Start(ctx, ref.Name, api.StartOptions{Services: act.Services, AttachTo: act.Services})
	case client.OpPause:
		return svc.Pause(ctx, ref.Name, api.PauseOptions{Services: act.Services})
	case client.OpUnpause:
		return svc.UnPause(ctx, ref.Name, api.PauseOptions{Services: act.Services})
	case client.OpKill:
		return svc.Kill(ctx, ref.Name, api.KillOptions{Services: act.Services})
	case client.OpRemove:
		// like `docker compose rm -f`: stopped containers only, and none to remove is not a failure
		err := svc.Remove(ctx, ref.Name, api.RemoveOptions{Services: act.Services, Force: true})
		if errors.Is(err, api.ErrNoResources) {
			return nil
		}
		return err
	case client.OpPull:
		return svc.Pull(ctx, project, api.PullOptions{})
	}
	return fmt.Errorf("unsupported operation %q", act.Kind)
}

type watchLog struct{ sink func(client.LogLine) }

func (w watchLog) emit(name, msg string, stderr bool) {
	w.sink(client.LogLine{Time: time.Now(), Service: serviceOf(name), Replica: name, Text: strings.TrimRight(msg, "\n"), Stderr: stderr, Note: true})
}
func (w watchLog) Log(name, msg string)    { w.emit(name, msg, false) }
func (w watchLog) Err(name, msg string)    { w.emit(name, msg, true) }
func (w watchLog) Status(name, msg string) { w.emit(name, msg, false) }

// Watch implements client.Client: a detached up when needed (gap G9), then
// api.Watch in this context; cancelling ctx ends watching and leaves the stack up.
func (c *Client) Watch(ctx context.Context, ref client.Ref, sink func(client.LogLine)) error {
	project, err := c.model(ctx, ref, true)
	if err != nil {
		return err
	}
	if project == nil {
		return errors.New("watch needs the compose file (label-only mode)")
	}
	svc, err := c.newOpService(func(client.OpUpdate) {})
	if err != nil {
		return err
	}
	snap, err := c.Snapshot(ctx, ref)
	if err == nil && !snap.HasContainers() {
		if err := dispatch(ctx, svc, ref, project, client.Action{Kind: client.OpUp}, func(client.OpUpdate) {}); err != nil {
			return err
		}
	}
	return svc.Watch(ctx, project, api.WatchOptions{
		LogTo: watchLog{sink: sink},
		Build: &api.BuildOptions{Deps: false, Progress: "plain", Out: io.Discard},
	})
}

// Inspect implements client.Client.
func (c *Client) Inspect(ctx context.Context, ref client.Ref, service string) (client.Inspection, error) {
	boxes, err := c.read.Ps(ctx, ref.Name, api.PsOptions{All: true, Services: []string{service}})
	if err != nil {
		return client.Inspection{}, err
	}
	var pick *api.ContainerSummary
	for i, b := range boxes {
		if b.Labels[api.OneoffLabel] == "True" {
			continue
		}
		if pick == nil || (stateOf(b).Faulty() && !stateOf(*pick).Faulty()) {
			pick = &boxes[i]
		}
	}
	if pick == nil {
		return client.Inspection{}, fmt.Errorf("service %s has no container", service)
	}
	res, err := c.cfg.Engine.ContainerInspect(ctx, pick.ID, mobyclient.ContainerInspectOptions{})
	if err != nil {
		return client.Inspection{}, err
	}
	return inspectionOf(res.Container), nil
}

func inspectionOf(r container.InspectResponse) client.Inspection {
	out := client.Inspection{Container: strings.TrimPrefix(r.Name, "/"), Restarts: r.RestartCount}
	if r.State != nil {
		out.OOMKilled = r.State.OOMKilled
		out.ExitCode = r.State.ExitCode
		out.StateError = r.State.Error
		out.StartedAt, _ = time.Parse(time.RFC3339Nano, r.State.StartedAt)
		if h := r.State.Health; h != nil {
			out.Status = string(h.Status)
			out.FailStreak = h.FailingStreak
			for i := len(h.Log) - 1; i >= 0; i-- {
				l := h.Log[i]
				out.Probes = append(out.Probes, client.ProbeResult{Start: l.Start, Duration: l.End.Sub(l.Start), ExitCode: l.ExitCode, Output: strings.TrimSpace(l.Output)})
			}
		}
	}
	if r.Config != nil && r.Config.Healthcheck != nil {
		h := r.Config.Healthcheck
		test := h.Test
		if len(test) > 1 {
			test = test[1:]
		}
		out.Probe = client.Probe{Test: strings.Join(test, " "), Interval: h.Interval, Timeout: h.Timeout, Retries: h.Retries, StartPeriod: h.StartPeriod}
	}
	return out
}

// Shell implements client.Client with a `docker compose exec` subprocess,
// run through tea.ExecProcess (the terminal is handed over).
func (c *Client) Shell(ref client.Ref, service string) (*exec.Cmd, error) {
	return c.Command(ref, client.Action{Command: "exec", Services: []string{service}, Args: []string{"sh"}})
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
