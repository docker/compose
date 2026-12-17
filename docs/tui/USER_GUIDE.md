# `docker compose tui` — user guide

```
docker compose tui [--read-only]
```

It always opens on the **project list**; the project of the current directory is
preselected. `enter` opens a project, `o` browses folders for a compose file, `ctrl+p`
opens the command palette, `?` lists every key, `q` quits. It needs a terminal
(otherwise it exits 1 and points to `ps`, `logs` and `events`).

## The cockpit

The top line says where you are: the project, the services, and on the right the docker **context**, the **Compose version** in use (what `docker compose version` prints for this binary; `dev <commit>` for a development build), the **engine** and its version, the time. On a narrow terminal the Compose version goes first; `?` always starts with it.

* **Service strip** — one tile per service: state (✔ healthy, ✗ unhealthy, ◔ starting,
  building n/m while this TUI builds it), CPU and memory when the tile is wide enough.
  `1`–`9` solo a service's logs, `0` shows all, `@` picks several, `←` `→` change the service.
  `tab` / `shift+tab` walk the sections: services, logs and, when the terminal is wide enough to show the details beside the logs, the details (`←` `→` then change its tab). Below that width `enter` opens the details in a popup.
* **Problem banner** — what is wrong and the next key (`!` diagnose). The diagnosis says
  which dependency blocks, shows the health probe log and the recent errors.
* **Logs** — merged, newest at the bottom. `/` searches, `f` follows, `t` timestamps,
  `w` wraps long lines (continuation rows start with `↳`).
* **Focus card** (wide terminals) and **details** (`enter`) — tabs: Diagnosis · Logs · Health ·
  Stats · Config · Inspect; `]` / `[` switch.
* **Activity** — the operations of this session with the exact `docker compose` command each one
  ran, and what the engine did in the last 30 minutes.

## Acting

| Key | Does |
|---|---|
| `r` `s` `S` `p` `e` `o` | restart · stop · start · pause · shell · open the first port; a picker asks which service (`enter` = the focused one, a digit = that one, `*` = all) |
| `R` `x` `ctrl+k` | force-recreate · remove stopped containers · kill — always ask first |
| `U` (or `u`) / `b` | **up / build** dialog, like the ones of `@` and `D`; it opens on the plain `docker compose up -d` (nothing marked = every service, build missing images only, pull per service), `enter` runs it: space marks services, `a` marks all, `n` none, `b` cycles build (missing only → always → never), `p` cycles pull (policy → always → missing → never), `r` force-recreate, `d` --no-deps, `o` --remove-orphans, `w` --wait (the last three run the classic command in the viewer); `f` opens the full form of `up` with everything kept; the exact command is shown before `enter` runs it. Reachable from the cockpit, the launchpad, the details and the diagnosis, by key and by mouse |
| `W` | watch on / off (starts the stack first when needed) |
| `D` | `down`; `v` adds volumes, `i` images (red); armed one second after it opens |
| `ctrl+p` | palette: type part of an action and a service (“rst api”, “logs db”, “down”); the command is shown |

A failed pull (`pull access denied`, unknown manifest, unreachable registry) leaves three
lines under the error: build it instead (`b`), `docker login`, or pull policy `never`.
`--read-only` disables every key that changes the project, and the ones that run a command in a container (`e`, `exec`, `run`, `attach`).

## Mouse

The mouse is on by default and does only what a key already does; the keyboard stays complete.

| Where | Click | Double click · other |
|---|---|---|
| service tile (cockpit) | focus it | open its details (popup, narrow terminals only) |
| tab of the focus card | switch to it | |
| a keycap or its label (footer, banner, dialogs, buttons) | press that key | |
| project list row | select it | open it |
| folder browser row, place, `o` | select / jump / open the compose file | go into the folder |
| palette item | run it | |
| `u`/`b` dialog: a service · the build or pull line | mark it · cycle it | |
| confirmation: a checkbox, Cancel, the red button | tick it, cancel, run (when armed) | |
| form: a field · a switch · a choice · a service | select · flip · next value · mark | |
| outside an overlay | close it | right click closes too |
| the wheel | scrolls the logs, the viewer, the help; moves in lists and pickers | |

**Selecting text** with the mouse needs the terminal: hold **Shift** while dragging (Option on macOS terminals, Fn in some;
iTerm2: Option). `COMPOSE_TUI_NO_MOUSE=1` turns the mouse capture off for good (and `TERM=dumb` does).
In the viewer `c` copies the whole output and `y` the command without selecting anything.

## Every command of `docker compose`

`ctrl+p`, then the name of the command (`ps`, `top`, `config`, `stop`, `cp`, `exec`, `publish`, `bridge convert`…):

* a **read-only** command runs at once for the whole project, its output opens in the **viewer**
  (`↑↓ pgup g G` scroll, `/` search, `n N` next, `w` wrap, `y` copy the command, `c` copy the output, `r` run again,
  `esc` close — which also stops a command that streams, like `logs` or `events`);
* `tab` opens the **form** of the command: one field per flag (space toggles, ←→ chooses, type for text),
  the **exact command** below, validation (`--build` with `--no-build`, a number that is not one…);
  `enter` runs it;
* a command that changes things leaves a row in the activity; a dangerous one (`down -v`, `rm -v`,
  `publish --with-env`, `push`, `kill`) asks first, armed after one second;
* `exec`, `run`, `attach` and a foreground `up` (untick `--detach`) give you the terminal and bring the TUI
  back when they end;
* `,` **settings**: `--profile` (the declared profiles are listed), `--env-file`, `--dry-run` (every command, key or form,
  then runs with `--dry-run` and changes nothing), `--compatibility`, `--all-resources`, `--parallel`, `--progress`.
  A pill in the header says when something is not the default.

`docs/tui/COVERAGE.md` lists every command and flag with where it is reached.

## Terminals

| Situation | What happens |
|---|---|
| smaller than 80×24 | "terminal too small" until it is enlarged |
| `NO_COLOR`, `--ansi never`, `TERM=dumb` | no colour; selection in reverse video, keys as `[key]` |
| non-UTF-8 locale, `TERM=linux`, `TERM=vt100`, `COMPOSE_TUI_ASCII=1` (or `true`) | ASCII borders and glyphs |
| engine stops | banner, last known state, actions disabled; logs and events resume by themselves when it is back |
| terminal closed (SIGHUP) | the TUI ends like `q`; containers keep running |

CPU and memory: Engine stats, one sample per container every 2 s, for the containers around
the focus (at most 12). The first sample shows `—` for CPU (a rate needs two). Windows
containers show `—`. On Docker Desktop CPU% is relative to the VM's CPUs.

## Limits (see GAPS.md)

Services are alphabetical (Compose exposes no file order), watch events are parsed from text,
declared `jobs:` are run through `docker compose run`, a build started from another shell is not
shown on the tiles.
