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
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The commands the TUI runs as the classic command (forms, the viewer, dry-run,
// jobs, the hand-offs) are run through this same binary (gap G25/G30: the CLI's
// flag handling and output formatting are private to cmd/compose): in the
// project's directory, with its files and name, the global settings, and the
// docker context the TUI itself uses.

func (c *Client) self() []string {
	if len(c.cfg.Self) > 0 {
		return c.cfg.Self
	}
	return []string{"docker", "compose"}
}

// argv is the full command line of act: the binary, the project, the settings, the command.
func (c *Client) argv(ref client.Ref, act client.Action) []string {
	return slices.Concat(c.self(), ref.ExecPrefix(), act.Argv())
}

func (c *Client) env() []string {
	env := os.Environ()
	if os.Getenv("DOCKER_HOST") != "" || os.Getenv("DOCKER_CONTEXT") != "" {
		return env
	}
	switch ctx := c.cfg.ContextName; {
	case ctx != "" && ctx != "default":
		env = append(env, "DOCKER_CONTEXT="+ctx)
	case c.cfg.Host != "":
		env = append(env, "DOCKER_HOST="+c.cfg.Host) // docker -H … compose tui
	}
	return env
}

// byName is the project as the containers alone describe it, for the commands
// that need nothing else (stop, down) when its compose files are gone: a folder
// that was deleted still leaves containers to stop or remove.
func byName(ref client.Ref, act client.Action) client.Ref {
	if cmd := act.Argv()[0]; cmd != "stop" && cmd != "down" {
		return ref
	}
	for _, f := range ref.ConfigFiles {
		if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
			ref.ConfigFiles, ref.WorkingDir, ref.Settings.EnvFiles = nil, "", nil // the env files are relative to the folder
			break
		}
	}
	return ref
}

func (c *Client) command(ctx context.Context, ref client.Ref, act client.Action) *exec.Cmd {
	ref = byName(ref, act)
	argv := c.argv(ref, act)
	var cmd *exec.Cmd
	if ctx != nil {
		cmd = exec.CommandContext(ctx, argv[0], argv[1:]...)
	} else {
		cmd = exec.Command(argv[0], argv[1:]...)
	}
	cmd.Dir = ref.WorkingDir
	cmd.Env = c.env()
	return cmd
}

// Command implements client.Client: the command for tea.ExecProcess.
func (c *Client) Command(ref client.Ref, act client.Action) (*exec.Cmd, error) {
	return c.command(nil, ref, act), nil //nolint:staticcheck // no context: the terminal owns the process
}

// Output implements client.Client: runs the command, line by line into sink,
// and returns its exit code. Cancelling ctx interrupts it (SIGINT) and, after
// a grace period, kills it.
func (c *Client) Output(ctx context.Context, ref client.Ref, act client.Action, sink func(client.LogLine)) (int, error) {
	return c.runCLI(ctx, c.command(ctx, ref, act), "", sink)
}

func (c *Client) runCLI(_ context.Context, cmd *exec.Cmd, service string, sink func(client.LogLine)) (int, error) {
	// on cancel ask compose to stop what it started rather than kill the client
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	cmd.Stdin = nil
	out, err := cmd.StdoutPipe()
	if err != nil {
		return -1, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	rd := bufio.NewReaderSize(out, 64*1024)
	for {
		// ReadLine has no line limit problem: an over-long line comes in pieces
		line, _, err := rd.ReadLine()
		if err != nil {
			break
		}
		sink(client.LogLine{Time: time.Now(), Service: service, Replica: service, Text: string(line)})
	}
	_, _ = io.Copy(io.Discard, out) // never leave the child blocked on a full pipe
	waitErr := cmd.Wait()
	code := cmd.ProcessState.ExitCode()
	var exit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exit) {
		return code, waitErr
	}
	return code, nil
}
