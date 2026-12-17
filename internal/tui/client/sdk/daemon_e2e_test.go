//go:build e2e && linux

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

package sdk

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

// A real daemon connection that is cut and restored. The engine of the
// sandbox is reached through a socat proxy: killing the proxy is what a
// stopped daemon looks like to the client (connection refused / reset),
// without touching the daemon itself.
type proxy struct {
	t    *testing.T
	sock string
	cmd  *exec.Cmd
}

func startProxy(t *testing.T, sock string) *proxy {
	t.Helper()
	p := &proxy{t: t, sock: sock}
	p.start()
	t.Cleanup(p.stop)
	return p
}

func (p *proxy) start() {
	p.t.Helper()
	cmd := exec.Command("socat", "UNIX-LISTEN:"+p.sock+",fork,unlink-early", "UNIX-CONNECT:/var/run/docker.sock")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	assert.NilError(p.t, cmd.Start())
	p.cmd = cmd
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(p.sock); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.t.Fatal("the proxy did not start")
}

// stop kills the proxy and every connection it forked.
func (p *proxy) stop() {
	if p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	_, _ = p.cmd.Process.Wait()
	p.cmd = nil
	_ = os.Remove(p.sock)
}

func TestDaemonCutAndRestored(t *testing.T) {
	for _, bin := range []string{"socat", "docker"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is needed", bin)
		}
	}
	if err := exec.Command("docker", "version").Run(); err != nil {
		t.Skip("no docker daemon")
	}
	if _, err := os.Stat("/var/run/docker.sock"); err != nil {
		t.Skip("the proxy reaches the daemon at /var/run/docker.sock")
	}
	const project = "tuicut"
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		assert.NilError(t, err, string(out))
	}
	_ = exec.Command("docker", "rm", "-f", project+"-web-1").Run()
	run("run", "-d", "--name", project+"-web-1", "--label", "com.docker.compose.project="+project, "--label", "com.docker.compose.service=web",
		"--label", "com.docker.compose.config-hash=x", "--label", "com.docker.compose.container-number=1", "--label", "com.docker.compose.oneoff=False",
		"busybox", "sh", "-c", "while true; do date; sleep 1; done")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", project+"-web-1").Run() })

	sock := filepath.Join(t.TempDir(), "d.sock")
	p := startProxy(t, sock)
	t.Setenv("DOCKER_HOST", "unix://"+sock)
	cl := daemonClient(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ref := client.Ref{Name: project}
	var lines, events atomic.Int64
	logsDone := make(chan struct{})
	go func() {
		defer close(logsDone)
		_ = cl.Logs(ctx, ref, client.LogsOpts{Tail: 1}, func(client.LogLine) { lines.Add(1) })
	}()
	go func() { _ = cl.Events(ctx, ref, time.Now(), func(client.Event) { events.Add(1) }) }()

	assert.NilError(t, cl.Ping(ctx))
	eventually(t, "log lines through the proxy", 15*time.Second, func() bool { return lines.Load() >= 2 })

	// the daemon goes away
	p.stop()
	eventually(t, "Ping to fail", 5*time.Second, func() bool { return cl.Ping(ctx) != nil })
	_, err := cl.Snapshot(ctx, ref)
	assert.Assert(t, err != nil, "a snapshot of a dead engine is an error the UI turns into the stale banner")
	time.Sleep(3 * time.Second)
	select {
	case <-logsDone:
		t.Fatal("the log stream gave up: it must wait for the engine")
	default:
	}

	// the daemon is back: the streams resume by themselves
	p = startProxy(t, sock)
	eventually(t, "Ping to answer again", 10*time.Second, func() bool { return cl.Ping(ctx) == nil })
	before := lines.Load()
	eventually(t, "log lines to flow again without reopening anything", 30*time.Second, func() bool { return lines.Load() >= before+3 })
	snap, err := cl.Snapshot(ctx, ref)
	assert.NilError(t, err)
	assert.Equal(t, len(snap.Services), 1)
	before = events.Load()
	run("restart", project+"-web-1")
	eventually(t, "events after the restart", 20*time.Second, func() bool { return events.Load() > before })
	_ = p
}
