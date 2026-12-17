# Coverage of the `docker compose` CLI by the TUI

Every command and flag of the cobra tree of `docker compose` and how the cockpit reaches it. The
table below is generated from the live tree (`internal/tui/client/flags_gen.go`) and from the
dispositions in `internal/tui/client/commands.go`; `go test ./internal/tui/coverage` fails when the
CLI gains or loses a command or a flag that this file does not know, and
`go test ./internal/tui/coverage -regen` rewrites it.

**Legend.** *covered*: reachable from the TUI with the exact classic command shown before it runs ·
*partial*: reachable with a stated difference · *n/a*: not a TUI matter, with the reason and the classic
command · *launch*: a flag of `docker compose tui` itself · *hidden*: hidden or deprecated in the CLI, not offered.

How a command runs (the "Where" column):

* **key** — a dedicated key of the cockpit (restart `r`, stop `s`, down `D`, …), implemented on the SDK.
* **form** — `ctrl+p`, the command's name, `tab`: a form with one field per visible flag and the exact
  command at the bottom; `enter` runs it and the output goes to the scrollable viewer.
* **viewer** — a read-only command: `ctrl+p`, `enter` runs it with its defaults at once, `tab` opens the form.
* **handoff** — an interactive command (`exec`, `run`, `attach`, a foreground `up`): the terminal is given
  to the classic command and comes back when it ends.
* Forms and viewers run **the classic command through this same binary** (no re-implementation of the
  CLI's flag handling, which Compose keeps private: gap G25), in the project's directory, with the
  project's files, name and the `,` settings; dry-run therefore applies to everything.

<!-- generated:begin -->

**40 commands** (leaf, hidden ones included): covered 39 · n/a 1 · hidden 0. **231 flags**: covered 208 · partial 2 · n/a 1 · launch 2 · hidden 18.

| Command | Flag | Status | Where | Exact CLI | Note |
|---|---|---|---|---|---|
| ***global*** | | covered | `,` settings |  | Docker Compose |
| | `--all-resources` | covered | `,` settings | `docker compose --all-resources <command>` |  |
| | `--ansi` | launch |  |  | given when starting the TUI; NO_COLOR and --ansi never are honoured |
| | `--compatibility` | covered | `,` settings | `docker compose --compatibility <command>` |  |
| | `--dry-run` | covered | `,` settings: every command, key or form, then runs as the classic command in the viewer | `docker compose --dry-run <command>` |  |
| | `--env-file` | covered | `,` settings | `docker compose --env-file KEY=VALUE <command>` |  |
| | `-f`, `--file` | covered | the browser (`o`), the project list, and -f when starting the TUI | `docker compose --file KEY=VALUE <command>` |  |
| | `--insecure-registry` | hidden |  |  | hidden or deprecated in the CLI |
| | `--no-ansi` | hidden |  |  | hidden or deprecated in the CLI |
| | `--parallel` | covered | `,` settings | `docker compose --parallel 1 <command>` |  |
| | `--profile` | covered | `,` settings: the declared profiles are listed, space toggles | `docker compose --profile KEY=VALUE <command>` |  |
| | `--progress` | partial | `,` settings | `docker compose --progress PROGRESS <command>` | applies to the commands the TUI runs as the classic command (forms, dry-run); the keys use the TUI's own progress display |
| | `--project-directory` | covered | the browser (`o`) and the project list | `docker compose --project-directory PROJECT-DIRECTORY <command>` |  |
| | `-p`, `--project-name` | covered | the project list; -p when starting the TUI | `docker compose --project-name PROJECT-NAME <command>` |  |
| | `--verbose` | hidden |  |  | hidden or deprecated in the CLI |
| | `-v`, `--version` | hidden |  |  | hidden or deprecated in the CLI |
| | `--workdir` | hidden |  |  | hidden or deprecated in the CLI |
| **`alpha`** | | covered | subcommands below |  | Experimental commands |
| **`alpha generate`** | | covered | palette `ctrl+p`: alpha generate (viewer) | `docker compose alpha generate` | EXPERIMENTAL - Generate a Compose file from existing containers |
| | `--format` | covered | form field | `docker compose alpha generate --format FORMAT` |  |
| | `--name` | covered | form field | `docker compose alpha generate --name NAME` |  |
| | `--project-dir` | covered | form field | `docker compose alpha generate --project-dir PROJECT-DIR` |  |
| **`alpha viz`** | | covered | palette `ctrl+p`: alpha viz (viewer) | `docker compose alpha viz` | EXPERIMENTAL - Generate a graphviz graph from your compose file |
| | `--image` | covered | form field | `docker compose alpha viz --image` |  |
| | `--indentation-size` | covered | form field | `docker compose alpha viz --indentation-size 1` |  |
| | `--networks` | covered | form field | `docker compose alpha viz --networks` |  |
| | `--ports` | covered | form field | `docker compose alpha viz --ports` |  |
| | `--spaces` | covered | form field | `docker compose alpha viz --spaces` |  |
| **`attach`** | | covered | palette `ctrl+p`: attach (handoff) | `docker compose attach SERVICE` | Attach local standard input, output, and error streams to a service's running container |
| | `--detach-keys` | covered | form field | `docker compose attach --detach-keys DETACH-KEYS SERVICE` |  |
| | `--index` | covered | form field | `docker compose attach --index 1 SERVICE` |  |
| | `--no-stdin` | covered | form field | `docker compose attach --no-stdin SERVICE` |  |
| | `--sig-proxy` | covered | form field | `docker compose attach --sig-proxy=false SERVICE` |  |
| **`bridge`** | | covered | subcommands below |  | Convert compose files into another model |
| **`bridge convert`** | | covered | palette `ctrl+p`: bridge convert (form) | `docker compose bridge convert` | Convert compose files to Kubernetes manifests, Helm charts, or another model |
| | `-o`, `--output` | covered | form field | `docker compose bridge convert --output OUTPUT` |  |
| | `--templates` | covered | form field | `docker compose bridge convert --templates TEMPLATES` |  |
| | `-t`, `--transformation` | covered | form field | `docker compose bridge convert --transformation KEY=VALUE` |  |
| | `-y`, `--yes` | covered | form field | `docker compose bridge convert -y` |  |
| **`bridge transformations`** | | covered | subcommands below |  | Manage transformation images |
| **`bridge transformations create`** | | covered | palette `ctrl+p`: bridge transformations create (form) | `docker compose bridge transformations create PATH` | Create a new transformation |
| | `-f`, `--from` | covered | form field | `docker compose bridge transformations create --from FROM PATH` |  |
| **`bridge transformations list`** | | covered | palette `ctrl+p`: bridge transformations list (viewer) | `docker compose bridge transformations list` | List available transformations |
| | `--format` | covered | form field | `docker compose bridge transformations list --format FORMAT` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose bridge transformations list -q` |  |
| **`build`** | | covered | palette `ctrl+p`: build (form) | `docker compose build` | Build or rebuild services |
| | `--build-arg` | covered | form field | `docker compose build --build-arg KEY=VALUE` |  |
| | `--builder` | covered | form field | `docker compose build --builder BUILDER` |  |
| | `--check` | covered | form field | `docker compose build --check` |  |
| | `--compress` | hidden |  |  | hidden or deprecated in the CLI |
| | `--force-rm` | hidden |  |  | hidden or deprecated in the CLI |
| | `-m`, `--memory` | covered | form field | `docker compose build --memory 512m` |  |
| | `--no-cache` | covered | form field | `docker compose build --no-cache` |  |
| | `--no-rm` | hidden |  |  | hidden or deprecated in the CLI |
| | `--parallel` | hidden |  |  | hidden or deprecated in the CLI |
| | `--print` | covered | form field | `docker compose build --print` |  |
| | `--progress` | hidden |  |  | hidden or deprecated in the CLI |
| | `--provenance` | covered | form field | `docker compose build --provenance PROVENANCE` |  |
| | `--pull` | covered | form field | `docker compose build --pull` |  |
| | `--push` | covered | form field | `docker compose build --push` | **red, asks first.** |
| | `-q`, `--quiet` | covered | form field | `docker compose build -q` |  |
| | `--sbom` | covered | form field | `docker compose build --sbom SBOM` |  |
| | `--ssh` | covered | form field | `docker compose build --ssh SSH` |  |
| | `--with-dependencies` | covered | form field | `docker compose build --with-dependencies` |  |
| **`commit`** | | covered | palette `ctrl+p`: commit (form) | `docker compose commit SERVICE` | Create a new image from a service container's changes |
| | `-a`, `--author` | covered | form field | `docker compose commit --author AUTHOR SERVICE` |  |
| | `-c`, `--change` | covered | form field | `docker compose commit --change KEY=VALUE SERVICE` |  |
| | `--index` | covered | form field | `docker compose commit --index 1 SERVICE` |  |
| | `-m`, `--message` | covered | form field | `docker compose commit --message MESSAGE SERVICE` |  |
| | `-p`, `--pause` | covered | form field | `docker compose commit --pause=false SERVICE` |  |
| **`config`** | | covered | palette `ctrl+p`: config (viewer) | `docker compose config` | Parse, resolve and render compose file in canonical format |
| | `--environment` | covered | form field | `docker compose config --environment` |  |
| | `--format` | covered | form field | `docker compose config --format FORMAT` |  |
| | `--hash` | covered | form field | `docker compose config --hash HASH` |  |
| | `--images` | covered | form field | `docker compose config --images` |  |
| | `--lock-image-digests` | covered | form field | `docker compose config --lock-image-digests` |  |
| | `--models` | covered | form field | `docker compose config --models` |  |
| | `--networks` | covered | form field | `docker compose config --networks` |  |
| | `--no-consistency` | covered | form field | `docker compose config --no-consistency` |  |
| | `--no-env-resolution` | covered | form field | `docker compose config --no-env-resolution` |  |
| | `--no-interpolate` | covered | form field | `docker compose config --no-interpolate` |  |
| | `--no-normalize` | covered | form field | `docker compose config --no-normalize` |  |
| | `--no-path-resolution` | covered | form field | `docker compose config --no-path-resolution` |  |
| | `-o`, `--output` | covered | form field | `docker compose config --output OUTPUT` | makes the command write: writes a file |
| | `--profiles` | covered | form field | `docker compose config --profiles` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose config -q` |  |
| | `--resolve-image-digests` | covered | form field | `docker compose config --resolve-image-digests` |  |
| | `--services` | covered | form field | `docker compose config --services` |  |
| | `--variables` | covered | form field | `docker compose config --variables` |  |
| | `--volumes` | covered | form field | `docker compose config --volumes` |  |
| **`cp`** | | covered | palette `ctrl+p`: cp (form) | `docker compose cp SRC DEST` | Copy files/folders between a service container and the local filesystem |
| | `--all` | covered | form field | `docker compose cp --all SRC DEST` |  |
| | `-a`, `--archive` | covered | form field | `docker compose cp -a SRC DEST` |  |
| | `-L`, `--follow-link` | covered | form field | `docker compose cp -L SRC DEST` |  |
| | `--index` | covered | form field | `docker compose cp --index 1 SRC DEST` |  |
| **`create`** | | covered | palette `ctrl+p`: create (form) | `docker compose create` | Creates containers for a service |
| | `--build` | covered | form field | `docker compose create --build` |  |
| | `--force-recreate` | covered | form field | `docker compose create --force-recreate` |  |
| | `--no-build` | covered | form field | `docker compose create --no-build` |  |
| | `--no-recreate` | covered | form field | `docker compose create --no-recreate` |  |
| | `--pull` | covered | form field | `docker compose create --pull always` |  |
| | `--quiet-pull` | covered | form field | `docker compose create --quiet-pull` |  |
| | `--remove-orphans` | covered | form field | `docker compose create --remove-orphans` |  |
| | `--scale` | covered | form field | `docker compose create --scale KEY=VALUE` |  |
| | `-y`, `--yes` | covered | form field | `docker compose create -y` |  |
| **`down`** | | covered | key `D` · palette `ctrl+p`: down (form) | `docker compose down` | Stop and remove containers, networks |
| | `--remove-orphans` | covered | form field | `docker compose down --remove-orphans` |  |
| | `--rmi` | covered | form field | `docker compose down --rmi local` | **red, asks first.** |
| | `-t`, `--timeout` | covered | form field | `docker compose down --timeout 1` |  |
| | `-v`, `--volumes` | covered | form field | `docker compose down -v` | **red, asks first.** |
| **`events`** | | covered | palette `ctrl+p`: events (viewer) | `docker compose events` | Receive real time events from containers |
| | `--json` | covered | form field | `docker compose events --json` |  |
| | `--since` | covered | form field | `docker compose events --since SINCE` |  |
| | `--until` | covered | form field | `docker compose events --until UNTIL` |  |
| **`exec`** | | covered | palette `ctrl+p`: exec (handoff) | `docker compose exec SERVICE COMMAND` | Execute a command in a running container |
| | `-d`, `--detach` | covered | form field | `docker compose exec -d SERVICE COMMAND` |  |
| | `-e`, `--env` | covered | form field | `docker compose exec --env KEY=VALUE SERVICE COMMAND` |  |
| | `--index` | covered | form field | `docker compose exec --index 1 SERVICE COMMAND` |  |
| | `-i`, `--interactive` | hidden |  |  | hidden or deprecated in the CLI |
| | `-T`, `--no-tty` | covered | form field | `docker compose exec -T SERVICE COMMAND` |  |
| | `--privileged` | covered | form field | `docker compose exec --privileged SERVICE COMMAND` |  |
| | `-t`, `--tty` | hidden |  |  | hidden or deprecated in the CLI |
| | `-u`, `--user` | covered | form field | `docker compose exec --user USER SERVICE COMMAND` |  |
| | `-w`, `--workdir` | covered | form field | `docker compose exec --workdir WORKDIR SERVICE COMMAND` |  |
| **`export`** | | covered | palette `ctrl+p`: export (form) | `docker compose export SERVICE` | Export a service container's filesystem as a tar archive |
| | `--index` | covered | form field | `docker compose export --index 1 SERVICE` |  |
| | `-o`, `--output` | covered | form field | `docker compose export --output OUTPUT SERVICE` | a tar archive on standard output cannot be shown: the form requires --output |
| **`images`** | | covered | palette `ctrl+p`: images (viewer) | `docker compose images` | List images used by the created containers |
| | `--format` | covered | form field | `docker compose images --format FORMAT` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose images -q` |  |
| **`kill`** | | covered | key `ctrl+k` · palette `ctrl+p`: kill (form) | `docker compose kill` | Force stop service containers |
| | `--remove-orphans` | covered | form field | `docker compose kill --remove-orphans` |  |
| | `-s`, `--signal` | covered | form field | `docker compose kill --signal SIGNAL` |  |
| **`logs`** | | covered | palette `ctrl+p`: logs (viewer) | `docker compose logs` | View output from containers |
| | `-f`, `--follow` | covered | form; the cockpit's log canvas follows by default | `docker compose logs -f` |  |
| | `--index` | covered | form field | `docker compose logs --index 1` |  |
| | `--no-color` | covered | form field | `docker compose logs --no-color` |  |
| | `--no-log-prefix` | covered | form field | `docker compose logs --no-log-prefix` |  |
| | `--since` | covered | form field | `docker compose logs --since SINCE` |  |
| | `-n`, `--tail` | covered | form field | `docker compose logs --tail TAIL` |  |
| | `-t`, `--timestamps` | covered | form field | `docker compose logs -t` |  |
| | `--until` | covered | form field | `docker compose logs --until UNTIL` |  |
| **`ls`** | | covered | palette `ctrl+p`: ls (viewer) | `docker compose ls` | List running compose projects |
| | `-a`, `--all` | covered | form field | `docker compose ls -a` |  |
| | `--filter` | covered | form field | `docker compose ls --filter name=VALUE` |  |
| | `--format` | covered | form field | `docker compose ls --format FORMAT` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose ls -q` |  |
| **`pause`** | | covered | key `p` · palette `ctrl+p`: pause (form) | `docker compose pause` | Pause services |
| **`port`** | | covered | palette `ctrl+p`: port (viewer) | `docker compose port SERVICE PRIVATE_PORT` | List port mappings or print the public port for a specific mapping for the service |
| | `--index` | covered | form field | `docker compose port --index 1 SERVICE PRIVATE_PORT` |  |
| | `--protocol` | covered | form field | `docker compose port --protocol PROTOCOL SERVICE PRIVATE_PORT` |  |
| **`ps`** | | covered | palette `ctrl+p`: ps (viewer) | `docker compose ps` | List containers |
| | `-a`, `--all` | covered | form field | `docker compose ps -a` |  |
| | `--filter` | covered | form field | `docker compose ps --filter FILTER` |  |
| | `--format` | covered | form field | `docker compose ps --format FORMAT` |  |
| | `--no-trunc` | covered | form field | `docker compose ps --no-trunc` |  |
| | `--orphans` | covered | form field | `docker compose ps --orphans=false` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose ps -q` |  |
| | `--services` | covered | form field | `docker compose ps --services` |  |
| | `--status` | covered | form field | `docker compose ps --status KEY=VALUE` |  |
| **`publish`** | | covered | palette `ctrl+p`: publish (form) | `docker compose publish 'REPOSITORY[:TAG]'` | Publish compose application |
| | `--app` | covered | form field | `docker compose publish --app 'REPOSITORY[:TAG]'` |  |
| | `--insecure-registry` | hidden |  |  | hidden or deprecated in the CLI |
| | `--oci-version` | covered | form field | `docker compose publish --oci-version OCI-VERSION 'REPOSITORY[:TAG]'` |  |
| | `--resolve-image-digests` | covered | form field | `docker compose publish --resolve-image-digests 'REPOSITORY[:TAG]'` |  |
| | `--with-env` | covered | form field | `docker compose publish --with-env 'REPOSITORY[:TAG]'` | **red, asks first.** |
| | `-y`, `--yes` | covered | form field | `docker compose publish -y 'REPOSITORY[:TAG]'` |  |
| **`pull`** | | covered | palette `ctrl+p`: pull (form) | `docker compose pull` | Pull service images |
| | `--ignore-buildable` | covered | form field | `docker compose pull --ignore-buildable` |  |
| | `--ignore-pull-failures` | covered | form field | `docker compose pull --ignore-pull-failures` |  |
| | `--include-deps` | covered | form field | `docker compose pull --include-deps` |  |
| | `--no-parallel` | hidden |  |  | hidden or deprecated in the CLI |
| | `--parallel` | hidden |  |  | hidden or deprecated in the CLI |
| | `--policy` | covered | form field | `docker compose pull --policy missing` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose pull -q` |  |
| **`push`** | | covered | palette `ctrl+p`: push (form) | `docker compose push` | Push service images |
| | `--ignore-missing` | covered | form field | `docker compose push --ignore-missing` |  |
| | `--ignore-push-failures` | hidden |  |  | hidden or deprecated in the CLI |
| | `--include-deps` | covered | form field | `docker compose push --include-deps` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose push -q` |  |
| **`restart`** | | covered | key `r` · palette `ctrl+p`: restart (form) | `docker compose restart` | Restart service containers |
| | `--no-deps` | covered | form field | `docker compose restart --no-deps` |  |
| | `-t`, `--timeout` | covered | form field | `docker compose restart --timeout 1` |  |
| **`rm`** | | covered | key `x` · palette `ctrl+p`: rm (form) | `docker compose rm` | Removes stopped service containers |
| | `-a`, `--all` | hidden |  |  | hidden or deprecated in the CLI |
| | `-f`, `--force` | covered | form field | `docker compose rm -f` |  |
| | `-s`, `--stop` | covered | form field | `docker compose rm -s` |  |
| | `-v`, `--volumes` | covered | form field | `docker compose rm -v` | **red, asks first.** |
| **`run`** | | covered | palette `ctrl+p`: run (handoff) | `docker compose run SERVICE` | Run a one-off command on a service |
| | `--build` | covered | form field | `docker compose run --build SERVICE` |  |
| | `--cap-add` | covered | form field | `docker compose run --cap-add KEY=VALUE SERVICE` |  |
| | `--cap-drop` | covered | form field | `docker compose run --cap-drop KEY=VALUE SERVICE` |  |
| | `-d`, `--detach` | covered | form; -d runs in the background and is shown as an activity, no hand-off | `docker compose run -d SERVICE` |  |
| | `--entrypoint` | covered | form field | `docker compose run --entrypoint ENTRYPOINT SERVICE` |  |
| | `-e`, `--env` | covered | form field | `docker compose run --env KEY=VALUE SERVICE` |  |
| | `--env-from-file` | covered | form field | `docker compose run --env-from-file KEY=VALUE SERVICE` |  |
| | `-i`, `--interactive` | covered | form field | `docker compose run --interactive=false SERVICE` |  |
| | `-l`, `--label` | covered | form field | `docker compose run --label KEY=VALUE SERVICE` |  |
| | `--name` | covered | form field | `docker compose run --name NAME SERVICE` |  |
| | `--no-deps` | covered | form field | `docker compose run --no-deps SERVICE` |  |
| | `--no-recreate` | covered | form field | `docker compose run --no-recreate SERVICE` |  |
| | `-T`, `--no-tty` | covered | form field | `docker compose run -T SERVICE` |  |
| | `-p`, `--publish` | covered | form field | `docker compose run --publish KEY=VALUE SERVICE` |  |
| | `--pull` | covered | form field | `docker compose run --pull always SERVICE` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose run -q SERVICE` |  |
| | `--quiet-build` | covered | form field | `docker compose run --quiet-build SERVICE` |  |
| | `--quiet-pull` | covered | form field | `docker compose run --quiet-pull SERVICE` |  |
| | `--remove-orphans` | covered | form field | `docker compose run --remove-orphans SERVICE` |  |
| | `--rm` | covered | form field | `docker compose run --rm SERVICE` |  |
| | `-P`, `--service-ports` | covered | form field | `docker compose run -P SERVICE` |  |
| | `-t`, `--tty` | hidden |  |  | hidden or deprecated in the CLI |
| | `--use-aliases` | covered | form field | `docker compose run --use-aliases SERVICE` |  |
| | `-u`, `--user` | covered | form field | `docker compose run --user USER SERVICE` |  |
| | `-v`, `--volume` | covered | form field | `docker compose run --volume KEY=VALUE SERVICE` |  |
| | `-w`, `--workdir` | covered | form field | `docker compose run --workdir WORKDIR SERVICE` |  |
| **`scale`** | | covered | palette `ctrl+p`: scale (form) | `docker compose scale SERVICE=REPLICAS` | Scale services  |
| | `--no-deps` | covered | form field | `docker compose scale --no-deps SERVICE=REPLICAS` |  |
| **`start`** | | covered | key `S` · palette `ctrl+p`: start (form) | `docker compose start` | Start services |
| | `--wait` | covered | form field | `docker compose start --wait` |  |
| | `--wait-timeout` | covered | form field | `docker compose start --wait-timeout 1` |  |
| **`stats`** | | covered | palette `ctrl+p`: stats (viewer) | `docker compose stats` | Display a live stream of container(s) resource usage statistics |
| | `--aggregate` | covered | form field | `docker compose stats --aggregate` |  |
| | `-a`, `--all` | covered | form field | `docker compose stats -a` |  |
| | `--all-projects` | covered | form field | `docker compose stats --all-projects` |  |
| | `--format` | covered | form field | `docker compose stats --format FORMAT` |  |
| | `--no-stream` | partial |  | `docker compose stats --no-stream` | the viewer shows one snapshot (a stream redraws the whole terminal); the tiles and the Stats tab show the live values |
| | `--no-trunc` | covered | form field | `docker compose stats --no-trunc` |  |
| **`stop`** | | covered | key `s` · palette `ctrl+p`: stop (form) | `docker compose stop` | Stop services |
| | `-t`, `--timeout` | covered | form field | `docker compose stop --timeout 1` |  |
| **`top`** | | covered | palette `ctrl+p`: top (viewer) | `docker compose top` | Display the running processes |
| **`tui`** | | n/a |  |  | this is the TUI; the classic commands are reached through the palette |
| | `--read-only` | launch |  |  | given when starting the TUI |
| **`unpause`** | | covered | key `p` · palette `ctrl+p`: unpause (form) | `docker compose unpause` | Unpause services |
| **`up`** | | covered | key `U` · palette `ctrl+p`: up (form) | `docker compose up` | Create and start containers |
| | `--abort-on-container-exit` | covered | form: runs in the foreground (hand-off) | `docker compose up --abort-on-container-exit` |  |
| | `--abort-on-container-failure` | covered | form field | `docker compose up --abort-on-container-failure` |  |
| | `--always-recreate-deps` | covered | form field | `docker compose up --always-recreate-deps` |  |
| | `--attach` | covered | form field | `docker compose up --attach KEY=VALUE` |  |
| | `--attach-dependencies` | covered | form field | `docker compose up --attach-dependencies` |  |
| | `--build` | covered | form field | `docker compose up --build` |  |
| | `-d`, `--detach` | covered | form field | `docker compose up -d` |  |
| | `--exit-code-from` | covered | form field | `docker compose up --exit-code-from EXIT-CODE-FROM` |  |
| | `--force-recreate` | covered | form field | `docker compose up --force-recreate` |  |
| | `--menu` | n/a |  |  | the navigation menu of a foreground up is replaced by the cockpit's keys (W watch, D down, the log canvas); classic: docker compose up --menu |
| | `--no-attach` | covered | form field | `docker compose up --no-attach KEY=VALUE` |  |
| | `--no-build` | covered | form field | `docker compose up --no-build` |  |
| | `--no-color` | covered | form field | `docker compose up --no-color` |  |
| | `--no-deps` | covered | form field | `docker compose up --no-deps` |  |
| | `--no-log-prefix` | covered | form field | `docker compose up --no-log-prefix` |  |
| | `--no-recreate` | covered | form field | `docker compose up --no-recreate` |  |
| | `--no-start` | covered | form field | `docker compose up --no-start` |  |
| | `--pull` | covered | form field | `docker compose up --pull always` |  |
| | `--quiet-build` | covered | form field | `docker compose up --quiet-build` |  |
| | `--quiet-pull` | covered | form field | `docker compose up --quiet-pull` |  |
| | `--remove-orphans` | covered | form field | `docker compose up --remove-orphans` |  |
| | `-V`, `--renew-anon-volumes` | covered | form field | `docker compose up -V` | **red, asks first.** |
| | `--scale` | covered | form field | `docker compose up --scale KEY=VALUE` |  |
| | `-t`, `--timeout` | covered | form field | `docker compose up --timeout 1` |  |
| | `--timestamps` | covered | form field | `docker compose up --timestamps` |  |
| | `--wait` | covered | form field | `docker compose up --wait` |  |
| | `--wait-timeout` | covered | form field | `docker compose up --wait-timeout 1` |  |
| | `-w`, `--watch` | covered | form field | `docker compose up -w` |  |
| | `-y`, `--yes` | covered | form field | `docker compose up -y` |  |
| **`version`** | | covered | palette `ctrl+p`: version (viewer) | `docker compose version` | Show the Docker Compose version information |
| | `-f`, `--format` | covered | form field | `docker compose version --format FORMAT` |  |
| | `--short` | covered | form field | `docker compose version --short` |  |
| **`volumes`** | | covered | palette `ctrl+p`: volumes (viewer) | `docker compose volumes` | List volumes |
| | `--format` | covered | form field | `docker compose volumes --format FORMAT` |  |
| | `-q`, `--quiet` | covered | form field | `docker compose volumes -q` |  |
| **`wait`** | | covered | palette `ctrl+p`: wait (form) | `docker compose wait` | Block until containers of all (or specified) services stop. |
| | `--down-project` | covered | form field | `docker compose wait --down-project` | makes the command write: **red, asks first.** |
| **`watch`** | | covered | key `W` · palette `ctrl+p`: watch (form) | `docker compose watch` | Watch build context for service and rebuild/refresh containers when files are updated |
| | `--no-up` | covered | form field | `docker compose watch --no-up` |  |
| | `--prune` | covered | form field | `docker compose watch --prune=false` |  |
| | `--quiet` | covered | form field | `docker compose watch --quiet` |  |

<!-- generated:end -->

## Known gaps and honest limits

(see also GAPS.md)

* **What "covered" proves.** `go test ./internal/tui/coverage` proves: the table matches the cobra tree; every
  covered flag has a form field and a palette entry (`TestEveryCommandOfTheTableIsInThePalette`); the exact command shown
  for each flag is accepted by the real parser of `docker compose` (`TestEveryExampleIsAcceptedByTheRealParser`). It does
  not prove the command does what the user wants: forms and viewers run the classic command, so its behaviour is the CLI's.
  Run on a real engine (the `testdata/shop` stack): `ps`, `top`, `images`, `volumes`, `ls`, `version`, `config`, `logs`,
  `stats`, `port`, `pull`, `alpha viz`, a `stop --timeout` form, an `exec` hand-off and a dry-run `down`
  (`internal/tui/tapes/coverage.tape`). The other commands have the form and the parser check but were not run by hand.
* **Keys use the SDK, the rest uses the CLI.** The one-key actions (restart, stop, start, pause, kill, rm, up, build, down, recreate, watch,
  job runs) call `pkg/api` directly. Every other command, and every form, runs the classic command through this same
  binary (G25–G30): flags and output are exactly the CLI's, the cost is a subprocess.
* **Output is the CLI's own.** A table is not re-rendered by the TUI: the viewer shows what `docker compose ps` prints.
  `--format json` gives the machine form; `c` copies it.
* **n/a, with the classic command**: `up --menu` (the cockpit replaces the navigation menu: `docker compose up --menu`);
  `tui` itself; `help` and `completion` are generated by cobra (not in the tree): `docker compose help <cmd>`, `docker compose completion <shell>`.
* **partial**: `--progress` (applies to the commands run as the classic command, not to the keys), `stats --no-stream`
  (the viewer shows one snapshot; the live values are on the tiles and the Stats tab).
* **export** needs `--output` (a tar archive on a terminal is of no use); `cp` to or from standard input (`-`) is not offered.
* **Mouse** is not a CLI matter: it is an input device of the cockpit (USER_GUIDE.md, "Mouse"). Every click does what a key does; `COMPOSE_TUI_NO_MOUSE=1` leaves the mouse to the terminal.
* **Guards.** A mutating form is refused under `--read-only` (the `watch` form included), and so are `exec`, `run`,
  `attach` and the `e` key: they run any command in a container. Under `--dry-run` the `W` key
  refuses (watch cannot be dry). The viewer has no keyboard for the child, so `rm` is run with `-f` (the TUI asked first).
* **Interactive commands** (`exec`, `run`, `attach`, a foreground `up`) depend on the terminal being handed over:
  they work like the classic command, and are the one thing that cannot run under `--dry-run` (the CLI refuses).
* **Compose-file order** (G14) is read from the files' `services:` keys; `include:` and `extends:` are not followed.
* **Not run**: Windows, macOS, Docker Desktop; `bridge` and `publish` (they need a bridge plugin / a registry) were checked
  by the parser and the form only.
