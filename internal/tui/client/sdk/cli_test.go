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
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

func TestCommandRunsThisBinaryInTheProjectWithItsSettingsAndContext(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	c := &Client{cfg: Config{Self: []string{"/opt/dc"}, ContextName: "desktop-linux"}}
	dir := t.TempDir()
	file := filepath.Join(dir, "compose.yaml")
	assert.NilError(t, os.WriteFile(file, []byte("services: {}\n"), 0o600))
	ref := client.Ref{Name: "shop", WorkingDir: dir, ConfigFiles: []string{file}, Settings: client.Settings{Profiles: []string{"debug"}, DryRun: true}}
	cmd := c.command(t.Context(), ref, client.Action{Command: "stop", Flags: []client.FlagValue{{Name: "timeout", Values: []string{"5"}}}, Services: []string{"api"}})
	assert.DeepEqual(t, cmd.Args, []string{"/opt/dc", "-f", file, "-p", "shop", "--profile", "debug", "--dry-run", "stop", "--timeout", "5", "api"})
	assert.Equal(t, cmd.Dir, dir)
	assert.Assert(t, slices.Contains(cmd.Env, "DOCKER_CONTEXT=desktop-linux"))
	// the default context is not forced; the host the TUI talks to is passed on (docker -H … compose tui)
	c.cfg.ContextName, c.cfg.Host = "default", "tcp://engine:2376"
	env := c.command(t.Context(), ref, client.Action{Command: "ps"}).Env
	assert.Assert(t, !slices.Contains(env, "DOCKER_CONTEXT=default"))
	assert.Assert(t, slices.Contains(env, "DOCKER_HOST=tcp://engine:2376"))
	// an explicit host of the environment wins
	t.Setenv("DOCKER_HOST", "unix:///elsewhere.sock")
	assert.Assert(t, !slices.Contains(c.command(t.Context(), ref, client.Action{Command: "ps"}).Env, "DOCKER_HOST=tcp://engine:2376"))
	t.Setenv("DOCKER_HOST", "")
	// plugin mode: docker compose
	assert.DeepEqual(t, (&Client{}).self(), []string{"docker", "compose"})
}

// stop and down need the containers only: when the files of the project are
// gone (a folder deleted), they find it by its name instead of failing on -f.
func TestStopAndDownFindAProjectWhoseFilesAreGoneByItsName(t *testing.T) {
	c := &Client{cfg: Config{Self: []string{"/opt/dc"}}}
	ref := client.Ref{Name: "shop", WorkingDir: "/gone/shop", ConfigFiles: []string{"/gone/shop/compose.yaml"}, Settings: client.Settings{Profiles: []string{"debug"}, EnvFiles: []string{".env.prod"}}}
	for _, act := range []client.Action{{Kind: client.OpStop}, {Command: "down"}} {
		cmd := c.command(t.Context(), ref, act)
		// the env files are relative to the project folder, which is not the working directory any more
		assert.DeepEqual(t, cmd.Args[:5], []string{"/opt/dc", "-p", "shop", "--profile", "debug"})
		assert.Assert(t, !slices.Contains(cmd.Args, "--env-file"))
		assert.Equal(t, cmd.Dir, "")
	}
	// up reads the compose file: it keeps asking for it, so that the error names it
	cmd := c.command(t.Context(), ref, client.Action{Kind: client.OpUp})
	assert.DeepEqual(t, cmd.Args[1:3], []string{"-f", "/gone/shop/compose.yaml"})
}

func TestOutputStreamsAndCancelInterrupts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell stub")
	}
	dir := t.TempDir()
	stub := filepath.Join(dir, "dc")
	assert.NilError(t, os.WriteFile(stub, []byte("#!/bin/sh\ntrap 'echo interrupted; exit 130' INT\necho started\nwhile :; do sleep 0.1; done\n"), 0o755))
	c := &Client{cfg: Config{Self: []string{stub}}}
	ctx, cancel := context.WithCancel(t.Context())
	var mu sync.Mutex
	var lines []string
	started := make(chan struct{})
	done := make(chan int, 1)
	go func() {
		code, _ := c.Output(ctx, client.Ref{Name: "p", WorkingDir: dir}, client.Action{Command: "events"}, func(l client.LogLine) {
			mu.Lock()
			defer mu.Unlock()
			if lines = append(lines, l.Text); len(lines) == 1 {
				close(started)
			}
		})
		done <- code
	}()
	select {
	case <-started: // the trap is installed before "started" is printed
	case <-time.After(8 * time.Second):
		t.Fatal("the command printed nothing")
	}
	cancel()
	select {
	case code := <-done:
		assert.Equal(t, code, 130)
	case <-time.After(8 * time.Second):
		t.Fatal("cancel did not end the command")
	}
	mu.Lock()
	defer mu.Unlock()
	assert.DeepEqual(t, lines, []string{"started", "interrupted"})
}
