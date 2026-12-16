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

package ui

import (
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

// Phase 6: every command of the CLI, through the palette, the generic form,
// the output viewer, the hand-off and the settings.

func TestPaletteRunsAReadOnlyCommandInTheViewer(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.fake.SetOutput("docker compose ps", 0, "NAME   IMAGE   STATUS", "shop-api-1   shop-api:dev   Up 2 minutes (unhealthy)")
	h.keysSeq("enter", "ctrl+p")
	h.typeText("ps list cont")
	h.key("enter")
	h.waitContain("shop-api-1")
	h.mustContain("$ docker compose ps")
	h.waitContain("exit 0")
	assert.DeepEqual(t, h.fake.OutputCalls(), []string{"docker compose ps"})
	assert.Assert(t, h.m.ov.vw.run.ctx.Err() != nil, "a finished command releases its context")
	h.key("esc")
	assert.Assert(t, h.m.ov.kind == ovNone)
}

func TestFormBuildsTheExactCommandAndRunsItInTheViewer(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("stop services")
	h.key("tab") // flags
	h.mustContain("--timeout")
	h.mustContain("$ docker compose stop api") // the focused service is preselected
	h.keysSeq("down", "5")
	h.mustContain("$ docker compose stop --timeout 5 api")
	h.key("enter")
	h.waitContain("exit 0")
	assert.DeepEqual(t, h.fake.OutputCalls(), []string{"docker compose stop --timeout 5 api"})
	// a mutating command leaves a row in the activity timeline
	h.key("esc")
	h.mustContain("stop")
	assert.Equal(t, h.m.ck.acts[0].cli, "docker compose stop --timeout 5 api")
}

func TestFormValidatesBeforeRunning(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("up create")
	h.key("tab")
	f := h.m.ov.fm
	assert.Equal(t, f.path, "up")
	for i, fl := range f.fields {
		if fl.name == "build" || fl.name == "no-build" {
			f.fields[i].on = true
		}
	}
	h.m.ov.fm = f
	h.key("enter")
	h.mustContain("--build and --no-build cannot be combined")
	assert.Equal(t, len(h.fake.OutputCalls()), 0)
}

func TestDangerousFlagAsksFirstAndIsRed(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("down stop and remove containers")
	h.key("tab")
	f := h.m.ov.fm
	assert.Equal(t, f.path, "down")
	for i, fl := range f.fields {
		if fl.name == "volumes" {
			f.fields[i].on = true
		}
	}
	h.m.ov.fm = f
	h.mustContain("--volumes: asks before running")
	h.key("enter")
	h.mustContain("Dangerous flags: --volumes")
	h.key("y") // typed ahead of the arming: ignored
	assert.Equal(t, len(h.fake.OutputCalls()), 0)
	h.send(armMsg{id: h.m.ov.cf.id})
	h.key("y")
	h.waitContain("exit 0")
	assert.DeepEqual(t, h.fake.OutputCalls(), []string{"docker compose down -v"})
}

func TestReadOnlyRefusesAMutatingForm(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, readOnly: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("stop services")
	h.key("tab")
	h.mustContain("read-only")
	assert.Assert(t, h.m.ov.kind != ovForm)
	// so is a command that runs in a container: it can change anything
	for _, q := range []string{"run Run a one-off command", "exec execute a command", "attach attach"} {
		h.key("ctrl+p")
		h.typeText(q)
		h.key("tab")
		h.mustContain("read-only")
		assert.Assert(t, h.m.ov.kind != ovForm, q)
	}
	h.key("e")
	h.mustContain("read-only")
	assert.Equal(t, len(h.fake.CommandCalls()), 0)
	// a read-only command is still allowed
	h.key("ctrl+p")
	h.typeText("images list")
	h.key("enter")
	h.waitContain("exit 0")
	assert.DeepEqual(t, h.fake.OutputCalls(), []string{"docker compose images"})
}

func TestClosingTheViewerCancelsTheCommand(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.fake.BlockOutput()
	h.keysSeq("enter", "ctrl+p")
	h.typeText("events receive")
	h.key("enter")
	h.waitContain("running")
	h.key("esc") // goleak (TestMain) fails the package if the command's goroutines survive
	assert.Assert(t, h.m.ov.kind == ovNone)
	h.key("/")
	h.send(tea.PasteMsg{Content: "nee\ndle"}) // a paste types into the search, minus its control runes
	assert.Equal(t, h.m.ck.query.val, "needle")
	h.key("esc")
}

func TestViewerSearchScrollAndWrap(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 100, h: 30, dark: true})
	var lines []string
	for i := 0; i < 80; i++ {
		lines = append(lines, "line "+itoa(i)+" of the output")
	}
	lines[60] = "the needle is here and then a long tail so that wrapping has something to do: " + strings.Repeat("abcdefghij ", 12)
	h.fake.SetOutput("docker compose config", 0, lines...)
	h.keysSeq("enter", "ctrl+p")
	h.typeText("config parse")
	h.key("enter")
	h.waitContain("exit 0")
	h.mustContain("line 79")
	assert.Assert(t, !h.contains("line 10 "))
	h.keysSeq("/", "n", "e", "e", "d", "l", "e", "enter")
	h.mustContain("needle")
	h.mustContain("match 1/1")
	h.key("g")
	h.mustContain("line 0 of")
	h.key("w")
	h.key("G")
	h.mustContain("line 79")
}

func TestExecFormHandsTheTerminalOverWithTheExactCommand(t *testing.T) {
	var ran []*exec.Cmd
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, exec: func(c *exec.Cmd, cb tea.ExecCallback) tea.Cmd {
		ran = append(ran, c)
		return func() tea.Msg { return cb(nil) }
	}})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("exec execute a command")
	h.key("tab")
	h.mustContain("$ docker compose exec api sh")
	h.mustContain("runs in the terminal")
	h.key("enter")
	h.waitContain("exec: exit 0")
	assert.DeepEqual(t, h.fake.CommandCalls(), []string{"docker compose exec api sh"})
	assert.Equal(t, len(ran), 1)
	assert.Equal(t, h.m.ck.acts[0].cli, "docker compose exec api sh")
	assert.Equal(t, len(h.fake.OutputCalls()), 0) // no viewer: the command owned the terminal
}

func TestUpWithoutDetachIsAForegroundHandOff(t *testing.T) {
	var ran int
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop(), exec: func(c *exec.Cmd, cb tea.ExecCallback) tea.Cmd {
		ran++
		return func() tea.Msg { return cb(nil) }
	}})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("up create and start")
	h.key("tab")
	h.mustContain("$ docker compose up -d") // detached by default
	f := h.m.ov.fm
	for i, fl := range f.fields {
		if fl.name == "detach" {
			f.fields[i].on = false
		}
	}
	h.m.ov.fm = f
	assert.Assert(t, !strings.Contains(h.screen(), "compose up -d"))
	h.mustContain("$ docker compose up")
	h.key("enter")
	h.waitContain("up: exit 0")
	assert.DeepEqual(t, h.fake.CommandCalls(), []string{"docker compose up"})
	assert.Equal(t, ran, 1)
}

func TestSettingsPrefixEveryCommandAndDryRunRoutesToTheViewer(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", ",")
	h.mustContain("Settings")
	h.mustContain("$ docker compose <command>")
	// a path with a space survives opening the settings
	m := h.m
	m.settings.EnvFiles = []string{"my env.file", "b.env"}
	assert.DeepEqual(t, m.openSettings().ov.fm.settingsOf().EnvFiles, []string{"my env.file", "b.env"})
	for i, fl := range h.m.ov.fm.fields {
		if fl.name == "dry-run" {
			h.m.ov.fm.fields[i].on = true
		}
	}
	h.mustContain("$ docker compose --dry-run <command>")
	h.key("enter")
	h.mustContain("DRY-RUN")
	// a key action is now the classic command with --dry-run, in the viewer: nothing is changed
	h.keysSeq("r", "enter")
	h.waitContain("exit 0")
	h.mustContain("$ docker compose --dry-run restart api")
	assert.Equal(t, len(h.fake.Calls()), 0)
	assert.DeepEqual(t, h.fake.OutputCalls(), []string{"docker compose --dry-run restart api"})
	h.key("esc")
	// a form command carries the settings too
	h.keysSeq("ctrl+p")
	h.typeText("top display")
	h.key("enter")
	h.waitContain("exit 0")
	h.mustContain("$ docker compose --dry-run top")
}

func TestEveryCommandOfTheTableIsInThePalette(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	have := map[string]bool{}
	for _, it := range h.m.ov.pal.items {
		if it.mode == palCommand {
			have[it.name] = true
		}
	}
	for path, d := range client.Dispositions {
		switch d.Exec {
		case client.ExecViewer, client.ExecForm, client.ExecHandoff:
			assert.Assert(t, have[path], "%q has a disposition but no palette entry", path)
			f, ok := newForm(path, client.Ref{}, []string{"api"}, "")
			assert.Assert(t, ok, path)
			// one field per visible, reachable flag
			info, _ := client.Command(path)
			want := len(d.Pos)
			for _, fl := range info.Flags {
				if st, _, _ := client.FlagStatus(path, fl); st == client.StatusCovered || st == client.StatusPartial {
					want++
				}
			}
			assert.Equal(t, len(f.fields), want, path)
		}
	}
}

func TestDownConfirmNamesWhatItDeletesAndOffersMoreFlags(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "D")
	h.mustContain("networks: shop_default")
	h.key("v")
	h.mustContain("shop_dbdata, shop_queue")
	h.key("f") // more flags: the down form, with what was ticked
	h.mustContain("--timeout")
	h.mustContain("$ docker compose down --remove-orphans -v")
	for i, fl := range h.m.ov.fm.fields {
		if fl.name == "timeout" {
			h.m.ov.fm.fields[i].text = "3"
		}
	}
	h.mustContain("--timeout 3")
	h.key("enter")
	h.mustContain("Dangerous flags: --volumes") // the form asks too
}

func TestUpDialogMoreFlagsKeepsMarksAndPolicies(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u", "space", "down", "space", "p")
	h.mustContain("$ docker compose up -d --pull always api cache")
	h.key("f")
	h.mustContain("$ docker compose up -d --pull always api cache")
	h.mustContain("--abort-on-container-exit")
	h.key("esc")
	assert.Equal(t, len(h.fake.OutputCalls()), 0)
}

// Journeys of the whole CLI surface, counted from the project list in keys
// that are not letters of a typed name (the palette is searched by typing).
func TestCommandJourneysBudget(t *testing.T) {
	t.Run("J7 the processes of api", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
		h.keysSeq("enter", "ctrl+p")
		h.typeText("top display")
		h.key("enter")
		h.waitContain("exit 0")
		h.mustContain("$ docker compose top")
		assert.Assert(t, h.keys-len("top display") <= 4, "%d keys", h.keys-len("top display"))
	})
	t.Run("J8 copy a file out of api", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
		h.keysSeq("enter", "ctrl+p")
		h.typeText("cp copy")
		h.key("tab")
		h.typeText("api:/etc/hostname")
		h.key("down")
		h.typeText("/tmp/hostname")
		h.key("enter")
		h.waitContain("exit 0")
		assert.DeepEqual(t, h.fake.OutputCalls(), []string{"docker compose cp api:/etc/hostname /tmp/hostname"})
		typed := len("cp copy") + len("api:/etc/hostname") + len("/tmp/hostname")
		assert.Assert(t, h.keys-typed <= 6, "%d keys", h.keys-typed)
	})
	t.Run("J9 a dry run of down", func(t *testing.T) {
		h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
		h.keysSeq("enter", ",", "down", "down", "space", "enter", "D")
		h.send(armMsg{id: h.m.ov.cf.id})
		h.key("y")
		h.waitContain("exit 0")
		h.mustContain("$ docker compose --dry-run down --remove-orphans")
		assert.Equal(t, len(h.fake.Calls()), 0)
		assert.Assert(t, h.keys <= 9, "%d keys", h.keys)
	})
}

func TestTabOnAKeyItemOpensTheFormOfItsCommand(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("restart worker")
	h.mustContain("docker compose restart worker")
	h.key("tab")
	h.mustContain("--no-deps")
	h.mustContain("$ docker compose restart worker") // the service of the item is marked
	h.key("esc")
	h.key("ctrl+p")
	h.typeText("down stop and remove the")
	h.key("tab")
	h.mustContain("--remove-orphans")
	assert.Equal(t, h.m.ov.fm.path, "down")
}

func TestWatchFormIsRefusedInReadOnlyAndWatchKeyInDryRun(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, readOnly: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("watch watch")
	h.key("tab")
	h.mustContain("read-only")
	assert.Assert(t, h.m.ov.kind != ovForm)

	d := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	d.keysSeq("enter", ",", "down", "down", "space", "enter", "W")
	d.mustContain("watch cannot run under --dry-run")
	assert.Assert(t, !d.m.ck.watchOn)
}

func TestRmFormForcesBecauseTheViewerCannotAnswerAPrompt(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("rm removes")
	h.key("tab")
	h.mustContain("$ docker compose rm -f api")
}

func TestABooleanThatIsOnByDefaultCanBeSwitchedOff(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("watch watch")
	h.key("tab")
	f := h.m.ov.fm
	assert.Assert(t, f.field("prune").on, "--prune is on by default in the CLI: the form says so")
	assert.Assert(t, !strings.Contains(f.action().CLI(f.ref), "prune"))
	f.field("prune").on = false
	assert.Assert(t, strings.Contains(f.action().CLI(f.ref), "--prune=false"), f.action().CLI(f.ref))
}

func TestACommandThatChangesTheProjectIsARunningOperationInTheViewer(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.fake.BlockOutput()
	h.keysSeq("enter", "ctrl+p")
	h.typeText("stop services")
	h.key("tab")
	h.key("enter")
	h.waitContain("running")
	assert.Equal(t, h.m.runningOps(), 1)
	h.key("ctrl+c") // asks before quitting
	assert.Assert(t, h.m.ov.kind == ovQuit)
	h.send(tea.PasteMsg{Content: "y"}) // a paste never answers the box
	assert.Assert(t, h.m.ov.kind == ovQuit)
	h.key("esc") // back to the viewer, whose run is still counted and still cancellable
	assert.Assert(t, h.m.ov.kind == ovViewer)
	assert.Equal(t, h.m.runningOps(), 1)
	h.key("esc")
}

func TestTheDisplayedCommandNamesTheProjectAndItsDirectory(t *testing.T) {
	ref := client.Ref{Name: "foo", WorkingDir: "/srv/shop", ConfigFiles: []string{"/srv/shop/sub/compose.yaml"}}
	assert.Equal(t, client.Action{Command: "down"}.CLI(ref), "docker compose -p foo --project-directory /srv/shop down")
	assert.DeepEqual(t, ref.ExecPrefix(), []string{"-f", "/srv/shop/sub/compose.yaml", "--project-directory", "/srv/shop", "-p", "foo"})
	same := client.Ref{Name: "shop", WorkingDir: "/srv/shop", ConfigFiles: []string{"/srv/shop/compose.yaml"}}
	assert.Equal(t, client.Action{Command: "down"}.CLI(same), "docker compose down")
}

func TestOutputIsMadeSafeToDraw(t *testing.T) {
	assert.Equal(t, cleanLine("a\tb"), "a    b")
	assert.Equal(t, cleanLine("10%\r50%\r100%"), "100%")
	assert.Equal(t, cleanLine("done\r"), "done")
	assert.Equal(t, cleanLine("\x1b[31mred\x1b[0m"), "red")
}
