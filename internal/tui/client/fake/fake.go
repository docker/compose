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

// Package fake is an in-memory client.Client: deterministic, no daemon. The
// unit tests, the golden frames and the offline VHS demos drive the UI with it.
package fake

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/docker/compose/v5/internal/tui/client"
)

// Fake implements client.Client.
type Fake struct {
	mu sync.Mutex

	EnvInfo client.Env
	// PingErr makes Ping and Snapshot fail, to script an unreachable engine.
	PingErr error
	// OpDelay is how long Run takes, so that progress is observable.
	OpDelay time.Duration

	here     *client.Ref
	projects []client.ProjectSummary
	files    map[string]client.Ref
	snaps    map[string]client.Snapshot
	inspects map[string]client.Inspection
	tails    map[string][]client.LogLine

	logSubs   map[int]chan client.LogLine
	eventSubs map[int]chan client.Event
	nextSub   int

	calls   []string
	actions []client.Action

	outputs    map[string]fakeOutput
	outputCall []string
	cmdCalls   []string
	blockOut   bool
	inspected  []string
	history    map[string][]client.Event // project → events of the past, replayed by Events when since reaches back
	stats      map[string]client.Usage   // container id → base sample
	statsCalls [][]string
	statsErr   error
	statsTick  int

	jobs      map[string][]string       // project → declared jobs
	jobRuns   map[string]*client.JobRun // project/job
	jobExit   map[string]int
	jobOutput map[string][]string
	runErr    map[client.OpKind]error
	runLog    map[client.OpKind][]client.OpUpdate
}

// New returns an empty fake.
func New() *Fake {
	return &Fake{
		EnvInfo:   client.Env{Context: "desktop-linux", Host: "unix:///var/run/docker.sock", ServerVersion: "29.1.2", ComposeVersion: "v2.40.3"},
		files:     map[string]client.Ref{},
		snaps:     map[string]client.Snapshot{},
		inspects:  map[string]client.Inspection{},
		tails:     map[string][]client.LogLine{},
		logSubs:   map[int]chan client.LogLine{},
		eventSubs: map[int]chan client.Event{},
	}
}

// AddProject registers a project; files are the paths Open resolves to it.
func (f *Fake) AddProject(sum client.ProjectSummary, snap client.Snapshot, tail []client.LogLine, files ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projects = append(f.projects, sum)
	snap.Ref = sum.Ref
	f.snaps[sum.Ref.Name] = snap
	f.tails[sum.Ref.Name] = tail
	for _, p := range files {
		f.files[p] = sum.Ref
	}
}

// SetHere sets the project resolved from the working directory.
func (f *Fake) SetHere(ref *client.Ref) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.here = ref
}

// SetHereInvalid makes the working directory hold a compose file that cannot be loaded.
func (f *Fake) SetHereInvalid(name, dir, problem string) {
	f.SetHere(&client.Ref{Name: name, WorkingDir: dir, Problem: problem})
}

// SetInspection scripts the engine's answer for a service.
func (f *Fake) SetInspection(project, service string, in client.Inspection) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inspects[project+"/"+service] = in
}

// SetSnapshot replaces the state of a project.
func (f *Fake) SetSnapshot(snap client.Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snaps[snap.Ref.Name] = snap
}

// SetPingErr makes the engine unreachable (nil restores it).
func (f *Fake) SetPingErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.PingErr = err
}

// FailRun makes every operation of that kind fail with err, after emitting updates.
func (f *Fake) FailRun(kind client.OpKind, err error, updates ...client.OpUpdate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runErr == nil {
		f.runErr, f.runLog = map[client.OpKind]error{}, map[client.OpKind][]client.OpUpdate{}
	}
	f.runErr[kind], f.runLog[kind] = err, updates
}

// Actions returns the operations run so far, as they were requested.
func (f *Fake) Actions() []client.Action {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]client.Action(nil), f.actions...)
}

// Calls returns the CLI equivalents of the operations run so far.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// PushLog delivers a log line to every Logs stream.
func (f *Fake) PushLog(l client.LogLine) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ch := range f.logSubs {
		select {
		case ch <- l:
		default:
		}
	}
}

// Emit delivers an event to every Events stream.
func (f *Fake) Emit(e client.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ch := range f.eventSubs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Env implements client.Client.
func (f *Fake) Env() client.Env { return f.EnvInfo }

// Ping implements client.Client.
func (f *Fake) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.PingErr
}

// Projects implements client.Client.
func (f *Fake) Projects(context.Context) ([]client.ProjectSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.PingErr != nil {
		return nil, f.PingErr
	}
	out := slices.Clone(f.projects)
	for i := range out {
		out[i].Here = f.here != nil && f.here.Name == out[i].Ref.Name
	}
	return out, nil
}

// Resolve implements client.Client.
func (f *Fake) Resolve(context.Context) (*client.Ref, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.here, nil
}

// Open implements client.Client.
func (f *Fake) Open(_ context.Context, paths []string) (client.Ref, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(paths) > 0 {
		if ref, ok := f.files[paths[0]]; ok {
			return ref, nil
		}
	}
	return client.Ref{}, fmt.Errorf("%v: no such compose file", paths)
}

// Snapshot implements client.Client.
func (f *Fake) Snapshot(_ context.Context, ref client.Ref) (client.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.PingErr != nil {
		return client.Snapshot{}, f.PingErr
	}
	snap, ok := f.snaps[ref.Name]
	if !ok {
		return client.Snapshot{Ref: ref}, nil
	}
	snap.Taken = time.Now()
	snap.Services = slices.Clone(snap.Services)
	for _, name := range f.jobs[ref.Name] {
		svc := client.Service{Name: name, Job: true, Schedule: "manual"}
		if r := f.jobRuns[ref.Name+"/"+name]; r != nil {
			cp := *r
			svc.JobRun = &cp
		}
		snap.Services = append(snap.Services, svc)
	}
	return snap, nil
}

func (f *Fake) subscribeLogs() (int, chan client.LogLine) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextSub++
	ch := make(chan client.LogLine, 256)
	f.logSubs[f.nextSub] = ch
	return f.nextSub, ch
}

// Events implements client.Client.
func (f *Fake) Events(ctx context.Context, ref client.Ref, since time.Time, sink func(client.Event)) error {
	f.mu.Lock()
	f.nextSub++
	id := f.nextSub
	ch := make(chan client.Event, 64)
	f.eventSubs[id] = ch
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.eventSubs, id)
		f.mu.Unlock()
	}()
	f.mu.Lock()
	past := slices.Clone(f.history[ref.Name])
	f.mu.Unlock()
	for _, e := range past {
		if e.Time.After(since) {
			sink(e)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			sink(e)
		}
	}
}

// Logs implements client.Client.
func (f *Fake) Logs(ctx context.Context, ref client.Ref, _ client.LogsOpts, sink func(client.LogLine)) error {
	id, ch := f.subscribeLogs()
	defer func() {
		f.mu.Lock()
		delete(f.logSubs, id)
		f.mu.Unlock()
	}()
	f.mu.Lock()
	tail := slices.Clone(f.tails[ref.Name])
	f.mu.Unlock()
	for _, l := range tail {
		sink(l)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case l := <-ch:
			sink(l)
		}
	}
}

// Run implements client.Client. It applies the operation to the snapshot.
func (f *Fake) Run(ctx context.Context, ref client.Ref, act client.Action, sink func(client.OpUpdate)) error {
	f.mu.Lock()
	f.calls = append(f.calls, act.CLI(ref))
	f.actions = append(f.actions, act)
	delay := f.OpDelay
	failure, updates := f.runErr[act.Kind], f.runLog[act.Kind]
	f.mu.Unlock()
	for _, u := range updates {
		sink(u)
	}
	if failure != nil {
		return failure
	}
	targets := act.Services
	if len(targets) == 0 {
		targets = []string{"*"}
	}
	for _, t := range targets {
		sink(client.OpUpdate{Resource: "Service " + t, Text: string(act.Kind), Status: "working"})
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.apply(ref, act)
	for _, t := range targets {
		sink(client.OpUpdate{Resource: "Service " + t, Text: string(act.Kind), Status: "done", Percent: 100})
	}
	return nil
}

func (f *Fake) apply(ref client.Ref, act client.Action) {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap, ok := f.snaps[ref.Name]
	if !ok {
		return
	}
	snap.Services = slices.Clone(snap.Services)
	for i, svc := range snap.Services {
		if len(act.Services) > 0 && !slices.Contains(act.Services, svc.Name) {
			continue
		}
		svc.Containers = slices.Clone(svc.Containers)
		switch act.Kind {
		case client.OpUp, client.OpStart, client.OpRestart, client.OpBuild, client.OpRecreate:
			if len(svc.Containers) == 0 {
				n := max(svc.Desired, 1)
				for r := 1; r <= n; r++ {
					svc.Containers = append(svc.Containers, client.Container{Name: fmt.Sprintf("%s-%s-%d", ref.Name, svc.Name, r), Number: r})
				}
			}
			for j := range svc.Containers {
				svc.Containers[j].State = client.StateRunning
				if svc.Healthcheck != "" {
					svc.Containers[j].State = client.StateHealthy
				}
			}
		case client.OpStop, client.OpKill:
			for j := range svc.Containers {
				svc.Containers[j].State = client.StateExited
			}
		case client.OpDown, client.OpRemove:
			svc.Containers = nil
		}
		snap.Services[i] = svc
	}
	f.snaps[ref.Name] = snap
}

// Watch implements client.Client.
func (f *Fake) Watch(ctx context.Context, ref client.Ref, sink func(client.LogLine)) error {
	f.mu.Lock()
	f.calls = append(f.calls, client.Action{Kind: client.OpWatch}.CLI(ref))
	f.mu.Unlock()
	sink(client.LogLine{Time: time.Now(), Note: true, Text: "watching"})
	<-ctx.Done()
	return nil
}

// Inspect implements client.Client.
func (f *Fake) Inspect(_ context.Context, ref client.Ref, service string) (client.Inspection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inspected = append(f.inspected, service)
	if in, ok := f.inspects[ref.Name+"/"+service]; ok {
		return in, nil
	}
	return client.Inspection{}, errors.New("no inspection for " + service)
}

// Shell implements client.Client.
func (f *Fake) Shell(ref client.Ref, service string) (*exec.Cmd, error) {
	return exec.Command("true", ref.Name, service), nil
}

// AddJobs declares jobs (the `jobs:` section) of a project.
func (f *Fake) AddJobs(project string, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.jobs == nil {
		f.jobs, f.jobRuns, f.jobExit, f.jobOutput = map[string][]string{}, map[string]*client.JobRun{}, map[string]int{}, map[string][]string{}
	}
	f.jobs[project] = append(f.jobs[project], names...)
}

// SetJobResult scripts what a job prints and its exit code.
func (f *Fake) SetJobResult(name string, exit int, output ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobExit[name], f.jobOutput[name] = exit, output
}

// RunJob implements client.Client.
func (f *Fake) RunJob(ctx context.Context, ref client.Ref, name string, sink func(client.LogLine)) (int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, client.Action{Kind: client.OpRun, Services: []string{name}}.CLI(ref))
	f.jobRuns[ref.Name+"/"+name] = &client.JobRun{Running: true, Started: Clock}
	out, exit, delay := f.jobOutput[name], f.jobExit[name], f.OpDelay
	f.mu.Unlock()
	for _, l := range out {
		sink(client.LogLine{Time: Clock, Service: name, Replica: name, Text: l})
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return 130, nil
		}
	}
	f.mu.Lock()
	f.jobRuns[ref.Name+"/"+name] = &client.JobRun{ExitCode: exit, Started: Clock, Ended: Clock.Add(3 * time.Second)}
	f.mu.Unlock()
	return exit, nil
}

// Snapshots returns a copy of the current snapshot of a project.
func (f *Fake) Snapshots(project string) client.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap := f.snaps[project]
	snap.Services = slices.Clone(snap.Services)
	return snap
}

// SetStats scripts the base sample of a container; Stats varies it a little on
// every call so that sparklines have something to draw. Containers without a
// script are not sampled (OK false).
func (f *Fake) SetStats(id string, u client.Usage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stats == nil {
		f.stats = map[string]client.Usage{}
	}
	u.ID, u.OK, u.HasCPU = id, true, true
	f.stats[id] = u
}

// SetStatsErr makes Stats fail (nil restores it).
func (f *Fake) SetStatsErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statsErr = err
}

// StatsCalls returns the container ids asked for by each Stats call.
func (f *Fake) StatsCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.statsCalls...)
}

// Stats implements client.Client.
func (f *Fake) Stats(_ context.Context, ids []string) ([]client.Usage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statsCalls = append(f.statsCalls, append([]string(nil), ids...))
	if f.statsErr != nil {
		return nil, f.statsErr
	}
	f.statsTick++
	wobble := []float64{1, 0.8, 1.1, 0.9, 1.2, 1.05, 0.85, 1.15}[f.statsTick%8]
	out := make([]client.Usage, len(ids))
	for i, id := range ids {
		out[i] = client.Usage{ID: id}
		if u, ok := f.stats[id]; ok {
			u.CPU *= wobble
			out[i] = u
		}
	}
	return out, nil
}

// SetHistory scripts the events the engine remembers for a project.
func (f *Fake) SetHistory(project string, evs ...client.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.history == nil {
		f.history = map[string][]client.Event{}
	}
	f.history[project] = evs
}

type fakeOutput struct {
	exit  int
	lines []string
}

// SetOutput scripts what the classic command (its exact CLI) prints and its exit code.
func (f *Fake) SetOutput(cli string, exit int, lines ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outputs == nil {
		f.outputs = map[string]fakeOutput{}
	}
	f.outputs[cli] = fakeOutput{exit: exit, lines: lines}
}

// BlockOutput makes Output wait for its context, like a command that streams.
func (f *Fake) BlockOutput() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blockOut = true
}

// OutputCalls returns the exact CLI of every Output call.
func (f *Fake) OutputCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.outputCall...)
}

// CommandCalls returns the exact CLI of every hand-off command built.
func (f *Fake) CommandCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmdCalls...)
}

// Output implements client.Client.
func (f *Fake) Output(ctx context.Context, ref client.Ref, act client.Action, sink func(client.LogLine)) (int, error) {
	cli := act.CLI(ref)
	f.mu.Lock()
	f.outputCall = append(f.outputCall, cli)
	out, ok := f.outputs[cli]
	block := f.blockOut
	f.mu.Unlock()
	if !ok {
		out = fakeOutput{lines: []string{"(fake) " + cli}}
	}
	for _, l := range out.lines {
		sink(client.LogLine{Time: Clock, Text: l})
	}
	if block {
		<-ctx.Done()
		return -1, ctx.Err()
	}
	return out.exit, nil
}

// Command implements client.Client.
func (f *Fake) Command(ref client.Ref, act client.Action) (*exec.Cmd, error) {
	f.mu.Lock()
	f.cmdCalls = append(f.cmdCalls, act.CLI(ref))
	f.mu.Unlock()
	return exec.Command("true"), nil
}

// InspectCalls returns the services the engine was asked about, in order.
func (f *Fake) InspectCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.inspected...)
}
