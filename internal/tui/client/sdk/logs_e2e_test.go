//go:build e2e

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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/flags"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/compose"
)

// daemonClient is a client on the daemon DOCKER_HOST points to.
func daemonClient(t *testing.T) *Client {
	t.Helper()
	dockerCli, err := command.NewDockerCli(command.WithOutputStream(io.Discard), command.WithErrorStream(io.Discard))
	assert.NilError(t, err)
	assert.NilError(t, dockerCli.Initialize(flags.NewClientOptions()))
	cl, err := New(Config{
		NewService: func(extra ...compose.Option) (api.Compose, error) {
			return compose.NewComposeService(dockerCli, extra...)
		},
		Engine: dockerCli.Client(),
		Host:   dockerCli.DockerEndpoint().Host,
	})
	assert.NilError(t, err)
	return cl
}

func eventually(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", d, what)
}

// A project that was never started: the log stream is armed before any
// container exists and must show what the first start prints, however late
// it attaches (the cockpit opened on a project nobody had run yet).
func TestLogsOfAProjectStartedAfterTheStreamWasArmed(t *testing.T) {
	if err := exec.Command("docker", "version").Run(); err != nil {
		t.Skip("no docker daemon")
	}
	const project = "tuifirstlogs"
	file := filepath.Join(t.TempDir(), "compose.yaml")
	assert.NilError(t, os.WriteFile(file, []byte("services:\n  web:\n    image: busybox\n    command: sh -c 'echo first-start-line; sleep 600'\n"), 0o600))
	down := func() { _ = exec.Command("docker", "compose", "-p", project, "-f", file, "down", "-t", "0").Run() }
	down()
	t.Cleanup(down)

	cl := daemonClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var got atomic.Bool
	go func() {
		_ = cl.Logs(ctx, client.Ref{Name: project}, client.LogsOpts{Tail: 200}, func(l client.LogLine) {
			if strings.Contains(l.Text, "first-start-line") {
				got.Store(true)
			}
		})
	}()
	time.Sleep(1500 * time.Millisecond) // the first attempt found nothing to follow
	out, err := exec.Command("docker", "compose", "-p", project, "-f", file, "up", "-d").CombinedOutput()
	assert.NilError(t, err, string(out))
	eventually(t, "the line printed by the first start", 20*time.Second, got.Load)
}
