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
3. **Cockpit**: header, service strip, problem banner, merged logs, focus card
   (≥ 180 columns), activity timeline, keycap footer, status pills.
   Overlays: help (`?`), verb picker, confirm, diagnosis (`!`), details (`enter`).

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
