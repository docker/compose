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
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

func TestCommandRunsThisBinaryInTheProjectWithItsSettingsAndContext(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	c := &Client{cfg: Config{Self: []string{"/opt/dc"}, ContextName: "desktop-linux"}}
	ref := client.Ref{Name: "shop", WorkingDir: "/srv/shop", ConfigFiles: []string{"/srv/shop/compose.yaml"}, Settings: client.Settings{Profiles: []string{"debug"}, DryRun: true}}
	cmd := c.command(t.Context(), ref, client.Action{Command: "stop", Flags: []client.FlagValue{{Name: "timeout", Values: []string{"5"}}}, Services: []string{"api"}})
	assert.DeepEqual(t, cmd.Args, []string{"/opt/dc", "-f", "/srv/shop/compose.yaml", "-p", "shop", "--profile", "debug", "--dry-run", "stop", "--timeout", "5", "api"})
	assert.Equal(t, cmd.Dir, "/srv/shop")
	assert.Assert(t, slices.Contains(cmd.Env, "DOCKER_CONTEXT=desktop-linux"))
	// the default context is not forced, and an explicit host wins
	c.cfg.ContextName = "default"
	assert.Assert(t, !slices.Contains(c.command(t.Context(), ref, client.Action{Command: "ps"}).Env, "DOCKER_CONTEXT=default"))
	// plugin mode: docker compose
	assert.DeepEqual(t, (&Client{}).self(), []string{"docker", "compose"})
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
	var lines []string
	done := make(chan int, 1)
	go func() {
		code, _ := c.Output(ctx, client.Ref{Name: "p", WorkingDir: dir}, client.Action{Command: "events"}, func(l client.LogLine) { lines = append(lines, l.Text) })
		done <- code
	}()
	time.Sleep(500 * time.Millisecond)
	cancel()
	select {
	case code := <-done:
		assert.Equal(t, code, 130)
	case <-time.After(8 * time.Second):
		t.Fatal("cancel did not end the command")
	}
	assert.DeepEqual(t, lines, []string{"started", "interrupted"})
}
