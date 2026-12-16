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

// Package tui is the interactive terminal UI of `docker compose tui`: the
// Cockpit. The cobra adapter lives in cmd/compose/tui.go; the UI talks to
// Compose only through client.Client.
package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/sirupsen/logrus"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/ui"
)

// NonTTYMessage is what the command says when it is not attached to a terminal.
const NonTTYMessage = ui.NonTTYMessage

// ErrNotInteractive is returned by Run when stdin or stdout is not a terminal.
var ErrNotInteractive = errors.New(NonTTYMessage)

// Options configures Run.
type Options struct {
	Client client.Client
	// Interactive is whether stdin and stdout are both terminals.
	Interactive bool
	// NoColor drops every colour (--ansi never, NO_COLOR).
	NoColor  bool
	ReadOnly bool
	// In and Out override the terminal streams; used by tests.
	In  io.Reader
	Out io.Writer
}

// Run shows the TUI until the user quits or ctx is cancelled.
func Run(ctx context.Context, opts Options) error {
	if !opts.Interactive {
		return ErrNotInteractive
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// The Compose library logs to stderr from many places; on an alternate
	// screen that would tear the display (gap G7).
	prev := logrus.StandardLogger().Out
	logrus.SetOutput(io.Discard)
	defer logrus.SetOutput(prev)

	th := ui.NewTheme(true)
	th.NoColor = opts.NoColor
	th.ASCII = !utf8Locale()
	home, _ := os.UserHomeDir()
	wd, _ := os.Getwd()
	model := ui.New(ui.Options{Context: ctx, Client: opts.Client, Theme: th, ReadOnly: opts.ReadOnly, Home: home, StartDir: wd})

	progOpts := []tea.ProgramOption{tea.WithContext(ctx)}
	if opts.In != nil {
		progOpts = append(progOpts, tea.WithInput(opts.In))
	}
	if opts.Out != nil {
		progOpts = append(progOpts, tea.WithOutput(opts.Out))
	}
	if opts.NoColor {
		progOpts = append(progOpts, tea.WithColorProfile(colorprofile.Ascii))
	}
	final, err := tea.NewProgram(model, progOpts...).Run()
	if m, ok := final.(ui.Model); ok {
		m.Shutdown()
	}
	model.Shutdown()
	if errors.Is(err, context.Canceled) || errors.Is(err, tea.ErrProgramKilled) || errors.Is(err, tea.ErrInterrupted) {
		return nil
	}
	return err
}

// utf8Locale reports whether the glyphs of the design system can be shown;
// Windows terminals and unset locales are assumed capable.
func utf8Locale() bool {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := os.Getenv(k); v != "" {
			u := strings.ToUpper(v)
			return strings.Contains(u, "UTF-8") || strings.Contains(u, "UTF8")
		}
	}
	return true
}
