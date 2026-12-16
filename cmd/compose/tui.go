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

package compose

import (
	"context"
	"os"
	"runtime/debug"
	"slices"

	"github.com/compose-spec/compose-go/v2/types"
	dockercli "github.com/docker/cli/cli"
	"github.com/docker/cli/cli-plugins/metadata"
	"github.com/docker/cli/cli/command"
	"github.com/spf13/cobra"

	"github.com/docker/compose/v5/internal"
	"github.com/docker/compose/v5/internal/tui"
	clientapi "github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/sdk"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/compose"
)

type tuiOptions struct {
	*ProjectOptions
	readOnly bool
}

func tuiCommand(p *ProjectOptions, dockerCli command.Cli, backendOptions *BackendOptions) *cobra.Command {
	opts := tuiOptions{ProjectOptions: p}
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Interactive terminal UI for the project (experimental)",
		Long: "A cockpit for the inner loop of a project: service strip, merged logs, activity timeline, " +
			"verb-first actions and a diagnosis card. It always opens on the list of the projects of the engine, " +
			"with the project of the current directory preselected; press o to open a compose file from a directory " +
			"browser and ? for the keys.",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		// not AdaptCmd: the TUI owns signal handling (bubbletea ignores SIGINT/SIGTERM while a child process has the terminal)
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTUI(cmd.Context(), cmd, dockerCli, backendOptions, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.readOnly, "read-only", false, "Disable every action that changes the project")
	return cmd
}

func runTUI(ctx context.Context, cmd *cobra.Command, dockerCli command.Cli, backendOptions *BackendOptions, opts tuiOptions) error {
	interactive := dockerCli.In().IsTerminal() && dockerCli.Out().IsTerminal()
	if !interactive {
		return dockercli.StatusError{StatusCode: 1, Status: tui.NonTTYMessage}
	}
	client, err := sdk.New(sdk.Config{
		// The TUI's own event processor, prompt and streams come last: they
		// replace the progress renderer the root command installed on stderr.
		NewService: func(extra ...compose.Option) (api.Compose, error) {
			return compose.NewComposeService(dockerCli, append(slices.Clone(backendOptions.Options), extra...)...)
		},
		Engine: dockerCli.Client(),
		ResolveProject: func(ctx context.Context) (*types.Project, string, error) {
			return opts.projectOrName(ctx, dockerCli)
		},
		Cwd:         cwd(),
		Self:        tuiSelf(),
		Version:     tuiVersion(internal.Version, debug.ReadBuildInfo),
		ContextName: dockerCli.CurrentContext(),
		Host:        dockerCli.DockerEndpoint().Host,
	})
	if err != nil {
		return err
	}
	dryRun, _ := cmd.Flags().GetBool("dry-run") // the spawned `docker compose` commands only get it through the Settings
	return tui.Run(ctx, tui.Options{
		Client:      client,
		Interactive: interactive,
		NoColor:     tuiNoColor(cmd),
		ReadOnly:    opts.readOnly,
		Settings: clientapi.Settings{
			Profiles:      opts.Profiles,
			EnvFiles:      opts.EnvFiles,
			Compatibility: opts.Compatibility,
			AllResources:  opts.All,
			DryRun:        dryRun,
		},
	})
}

// tuiNoColor reads the root --ansi flag the way PersistentPreRunE resolves it
// (there is no getter): COMPOSE_ANSI and --ansi never / --no-ansi. NO_COLOR is
// honoured by tui.Run.
func tuiNoColor(cmd *cobra.Command) bool {
	composeCmd, err := findComposeCommand(cmd)
	if err != nil {
		return false
	}
	ansi, _ := composeCmd.Flags().GetString("ansi")
	if v, ok := os.LookupEnv("COMPOSE_ANSI"); ok && !composeCmd.Flags().Changed("ansi") {
		ansi = v
	}
	noAnsi, _ := composeCmd.Flags().GetBool("no-ansi")
	return ansi == "never" || noAnsi
}

func cwd() string {
	wd, _ := os.Getwd()
	return wd
}

// tuiSelf is the command that runs this compose again, for the commands the TUI
// runs as the classic command: this very binary when run standalone (so that a dev
// build is not replaced by the installed one), the docker CLI that started us
// (`docker compose`) when run as its plugin.
func tuiSelf() []string {
	if docker := os.Getenv(metadata.ReexecEnvvar); docker != "" {
		return []string{docker, "compose"}
	}
	if exe, err := os.Executable(); err == nil {
		return []string{exe}
	}
	return []string{"docker", "compose"}
}

// tuiVersion is the version shown in the header: the one `docker compose version`
// prints for this build. A build that was not given one ("dev") shows the commit
// it was built from when the toolchain recorded it.
func tuiVersion(version string, buildInfo func() (*debug.BuildInfo, bool)) string {
	if version != "" && version != "dev" {
		return version
	}
	if bi, ok := buildInfo(); ok {
		rev, dirty := "", ""
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					dirty = "+"
				}
			}
		}
		if len(rev) >= 7 {
			return "dev " + rev[:7] + dirty
		}
	}
	return "dev"
}
