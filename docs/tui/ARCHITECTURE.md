# Architecture of `docker compose tui` (UX C, Cockpit)

```
cmd/compose/tui.go          cobra adapter (package compose): resolver closure, NO_COLOR, TTY check
internal/tui/run.go         Run(): logrus muted, theme, tea.Program
internal/tui/client         Client interface + plain data types (the only door to Compose)
internal/tui/client/sdk     Client on pkg/api + Engine API (inspect, ping)
internal/tui/client/fake    in-memory Client: tests, goldens, offline demos
internal/tui/logbuf         bounded per-service log rings merged by arrival order
internal/tui/ui             Bubble Tea v2 model (pure Update), views, overlays, tests
```

Rules kept:

* **Elm**: `Update` never touches the outside world. Everything effectful is a
  `tea.Cmd` (`resolveCmd`, `snapshotCmd`, `runAction`…). Streams (logs, events,
  an operation's progress, watch) are `pump`s: a goroutine bound to a context
  turns an SDK callback into batched messages (≤ 33 ms windows, ≤ 2 000 items), so
  the UI redraws at most ~30 times a second whatever the log rate.
* **Copy on update**: the cockpit state is cloned before it changes; maps and
  slices are replaced, never mutated. The log buffer is the one shared, bounded
  structure (20 000 lines per service by default).
* **No goroutine leaks**: every pump owns a cancel func, kept in the model and
  released by `stopCmd` when the project screen is left or the program quits;
  `goleak` guards the `ui` tests.
* **Compose is a black box**: `ui` imports `client`, never `pkg/compose` or
  Compose internals. `client/sdk` imports `pkg/api` and `pkg/compose` (public).
* **Each operation has its own `api.Compose`** with its own event processor (G4).
* **Degradation**: no TTY → exit 1 with a pointer to the classic commands; `NO_COLOR`
  / `--ansi never` → no colour, reverse video for selection, `[key]` for keycaps;
  non-UTF-8 locale → ASCII glyphs and borders; < 80×24 → "terminal too small";
  engine lost → banner + last known state, actions disabled, retry every 3 s.

## Screens

1. **Projects** (always the first screen, also in a directory without a compose
   file): projects of the engine, the project of the working directory first and
   preselected, `o` to browse.
2. **Directory browser**: the Bubbles `filepicker` wrapped with a path line, a
   "compose project here" detector (`o` opens it with its override file), places
   (`~`, `/`, start folder, folders of known projects), typed path (`g`).
3. **Cockpit**: header, service strip (state, CPU/MEM, build step), problem
   banner, merged logs (`w` wraps), focus card with tabs (≥ 180 columns),
   activity timeline (backfilled from 30 minutes of engine events), keycap
   footer, status pills. Overlays: help (`?`), command palette (`ctrl+p`),
   verb picker, up…/build… dialog (`u`, `b`), confirm, diagnosis (`!`),
   details (`enter`, the same tabs).

## Added in the production-ready pass

* **Stats (G1)**: `Client.Stats` samples containers through the Engine API
  (`ContainerStats`, one-shot: no stream, no previous-sample wait). The CPU
  percentage is a delta between two of our own samples (kept in `client/sdk`,
  pruned to the containers still asked for). The cockpit polls from its tick, every
  2 s, for at most 12 running containers around the focus (a service is sampled
  whole or not at all) and keeps 32 samples per service; a poll is a `tea.Cmd`, so
  no goroutine is added. Numbers older than 10 s are never shown.
* **Command palette** (`palette.go`): items are generated from the same verb table
  as the keys. Choosing one calls what the key calls (`applyVerb`, `runAction`,
  `openConfirm`, `keysCockpit`…): confirmations, `--read-only` and engine-lost
  refusal apply unchanged. Fuzzy matching is written here (no dependency).
* **Project previews** (`preview.go`): the selected project's services, read with
  `Snapshot` from the tick (one read per project per 5 s, cache ≤ 100).
* **Robustness**: a panicking stream producer ends that stream with a visible note
  (`pump` recover); `Run` returns a Bubble Tea panic as an error and ends on SIGHUP
  with the terminal restored; `TERM=dumb|linux|vt100` and `COMPOSE_TUI_ASCII` select
  ASCII, `NO_COLOR` / `TERM=dumb` no colour. A real daemon cut is tested
  (`client/sdk/daemon_e2e_test.go`, build tag `e2e`).

## Phase 6: the whole CLI surface

* **One inventory, one table.** `client/flags_gen.go` is the cobra tree of `docker compose`
  (generated, 44 commands, 231 flags); `client/commands.go` says how each command is reached
  (viewer, form, hand-off, key). `docs/tui/COVERAGE.md` is rendered from both and
  `go test ./internal/tui/coverage` fails when the CLI gains a command or a flag the table does not
  know, when a disposition names something that does not exist, or when the exact command shown for
  a flag is not accepted by the real parser.
* **Generic mechanisms, no bespoke screens**: the palette lists every command (`palCommand`); the
  form (`ui/form.go`) has one field per visible flag (bool, choice, text, int, list, services) and
  shows the exact command; the viewer (`ui/viewer.go`) runs a command and shows its output;
  the hand-off (`ui/handoff.go`) gives the terminal to `exec`/`run`/`attach`/foreground `up`; the
  settings (`ui/settings.go`) are the global flags. One renderer, `Action.Argv`/`CLI`, produces what is
  shown and what is run.
* **Executor rule.** The keys keep the SDK paths. Everything else runs the classic command through this
  binary (`sdk.Config.Self`, `client/sdk/cli.go`: G25), so flags and output are exactly the CLI's.
  Dry-run therefore applies to everything (G28).
* **Guards are shared**: a mutating command asks first when it is dangerous (`down -v`, `rm -v`,
  `publish --with-env`, `wait --down-project`, push, kill) with the confirmation armed after 1 s,
  `--read-only` refuses every mutating form, a read-only command is always allowed.

## Mouse

What can be clicked is **marked in the rendered strings** with zero-width OSC 777 sequences (`rend.hit`,
`ui/hit.go`); `render()` removes them and turns them into rectangles in screen coordinates (`extractHits`: it tracks the
cell width of what precedes each mark, so boxes, side-by-side panes and a modal spliced over a screen need no
position bookkeeping) before the frame goes out, so the terminal never sees them. The rectangles are kept in a
`hitBox` that `Update` reads: Bubble Tea draws after every update, so a click always meets the frame the user saw.
An open overlay hides the marks of the screen under it. A click is the key press it stands for (`press`), or a
selection (`hitCursor`, `hitFocus`, `hitTab`, `hitCell`), so every guard of the keys applies. A stray click does not
close a running mutating command or a form that has been edited. `Options.NoMouse` / `COMPOSE_TUI_NO_MOUSE`.

## What comes from outside is never trusted on the screen

Strings from compose files, the engine, paths and container output may hold escape bytes. The click marks carry a secret
nonce (a string cannot forge one), log lines and command output are cleaned when they arrive (`cleanLine`), and every
frame is reduced to text and SGR colours before it is drawn (`sanitizeFrame`): no cursor move, screen clear, title,
alternate-screen switch or other control sequence can come from data.

## Docker Desktop and the plain Engine

Nothing branches on the context name. Differences that show: CPU% is relative to
the CPUs of the Desktop VM; the first call after Resource Saver wakes the VM is
slow (the 1.5 s per-container stats timeout shows "—" until it answers, and the
snapshot is retried every 3 s while the engine is unreachable); Windows containers report no CPU counters and show "—".
macOS and Windows are cross-compiled and vetted (`GOOS=darwin|windows go vet
./internal/tui/...`) but were not run on those systems.

## Why the Bubbles filepicker

Evaluated against a hand-written browser (the first version of this branch). The
filepicker brings listing, cursor, paging, hidden-file handling and the parent
stack for free, reaches any directory (`Back` goes to `filepath.Dir`, up to the
root), and is the component Charm users expect. It cannot jump to a path, show
which folder holds a compose file or select "the folder itself", so those are
added around it: a fresh picker is created for every jump (its back stack resets),
a Cmd scans the folder for compose files, and `o`/`g`/`~`/`/`/digits are handled
before the picker sees a key. Cost: `github.com/dustin/go-humanize`, a transitive
dependency of the filepicker, approved by the maintainer.
