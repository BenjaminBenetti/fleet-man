# Development

Command reference for building and testing fleet-man. The devcontainer ships the
full toolchain (Go, Docker, buf, golangci-lint, and minikube/kubectl/kubectx/kubens/k9s).

## Build

```bash
make build                          # go build ./...
go build -o ./bin/fleet ./cmd/fleet # build just the fleet binary
make dist VERSION=v1.2.3            # release binaries in dist/ (static linux, darwin, fleet-pod)
make gui                            # build the GUI (node 24) for go build to embed
make pod-binaries                   # fleet-pod + static tmux per arch into ~/.fleet/bin (docker buildx)
```

Every linux release binary is static (`CGO_ENABLED=0`). `fleet-pod` is the
`-tags nok8s` build for Kubernetes pods, without client-go. The tmux bundle builds
natively per arch, so a foreign arch needs QEMU binfmt; without it, pass
`POD_ARCHES=amd64` (or your host arch).

For Application panel telemetry, build the Linux helper with
`CGO_ENABLED=0 go build -o ./bin/fleet ./cmd/fleet`. The capture and receiver
containers run this same binary in an empty filesystem. A dynamically linked
build can run discovery inside the instance and still fail to start in those
containers because there is no dynamic loader or libc. Passive capture also
requires Docker to allow `NET_RAW`.

### Linux helpers on macOS or a different CPU architecture

For non-Kubernetes instances, Fleet probes the instance with `uname` and stages
`fleet-linux-amd64` or `fleet-linux-arm64` at `/usr/bin/fleet`. A compatible Linux
host executable is reused. Otherwise Fleet uses `FLEET_LINUX_BINARY_AMD64` or
`FLEET_LINUX_BINARY_ARM64`, then `~/.fleet/bin/fleet-linux-<arch>`, then downloads
the full Linux binary from the host's exact release. Downloads are checked
against that release's `checksums.txt`; all candidates must match the Linux
architecture, full build flavor and Fleet build identity. The candidate is moved from `/tmp` to a unique sibling of `/usr/bin/fleet`,
so a `noexec` `/tmp` is supported. Its `version` must run successfully before
services are stopped and a same-directory rename atomically replaces `fleet`.

Unstamped dev builds never download a release or fall back to `latest`. A cached
dev cross-build must have the same clean VCS revision. For dirty trees or builds
without VCS metadata, explicitly point the appropriate `FLEET_LINUX_BINARY_*`
variable at a binary built from the **same source tree** as the host daemon:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /tmp/fleet-linux-arm64 ./cmd/fleet
export FLEET_LINUX_BINARY_ARM64=/tmp/fleet-linux-arm64
```

Set the override in the daemon's environment and restart the daemon. Matching
recorded build identities are still required; an explicit override attests that
the unrecorded source changes match. A stamped development version with no GitHub
release likewise needs a matching locally built binary (with the same version
ldflag). Missing or invalid artifacts fail before the service-stop hook.
Kubernetes continues to use its separate `fleet-pod` artifacts and overrides.

## Adding an agent question source

Fleet's ordinary run-state detectors live in `internal/agentdetect`. An agent
that can identify an unanswered question and its terminal can also implement
the `QuestionSource` interface from `internal/questions`. Keep that adapter
with the agent's own evidence reader, as `internal/claudequestion` does for
Claude Code's `AskUserQuestion` hook.

1. Give the adapter a stable source ID matching its agent tool key. Keep its
   lifecycle handling and any helper installation with that agent. Record a new
   opaque ID for each question, including a second question in the same turn.
   Keep the question and answer in the terminal.
2. Implement `AnyLiveScript` and `VisitScript`. Report a visit episode as
   `rawID %pane active` while it is open and `rawID %pane seen` after it
   closes. Each probe can report up to 128 episodes. Scope it to the visit
   directory and actual session Fleet passes in. Verify the terminal owner's
   lifetime so pane or session reuse cannot revive a stale question.
3. Implement `TargetScript` for the same episode, session and pane.
   Return success only while that owner still has the question open. Register
   the adapter once in `internal/questions/builtin.go`.

Fleet qualifies episode IDs by source. When several sources are waiting on one
instance, the tracker attributes its row indicator to the lexicographically
first source ID. The workflow actor journals each source's episodes
independently. The GUI rechecks the journal and terminal ownership on attach.
Agents without this capability continue to use their usual working and idle
states.

## Test

```bash
make test                # go test ./...  (unit)
go vet ./...
golangci-lint run ./...  # client/server import boundary (depguard)
make mod-test            # fleet status mod: claude plugin validate + test (needs claude)
make check-static check-nok8s      # dist/ binaries static; no client-go in fleet-pod
make startup-budget BASE_REF=main  # cold start + RSS budgets vs main
```

### Known flaky tests

Rerun these before chasing them in an unrelated change; fix one when you
can make it fail on purpose. Each failed only under heavy host load.

| Test | Seen | What happens |
| --- | --- | --- |
| `internal/podagent` `TestTakeoverHungHolder` | once, load average ~50 | the SIGSTOPped agent ends with exit 0, not SIGKILL; 60/60 under CPU stress since |
| `internal/mcpbridge` `TestBridgeWithGoSDK` | once | "lost the connection to the fleet daemon" for the call after the restart |
| `internal/server` `TestGitHostKeyStreamRequiresRemoteToken` | on CI | `Send` meets `io.EOF` before the refusal |
| `internal/server` `TestEditorSessionWritesTheConfigAndLogs` | once, `-race` beside ten clusters | the creation log read before its unfinished line was ended |
| `integration/tests/716_deb_cache.sh` (kubernetes) | 2 of 4 runs beside other clusters | `hits 0 -> 0`: the apt detector answered DIRECT |
| `integration/tests/809_k8s_relay_failure_logged.sh` | once | the TUI's tmux server went away after C-c in the log stream |

Tests that hang up a child (`TestAbortHangsUpATTY`, the SIGHUP case of
`TestRecorderDiesWithFleetHoweverFleetDies`) skip when SIGHUP is ignored in
the test process, as under `nohup`: the child inherits it.

## GUI

`fleet` and `fleet gui` open the same desktop GUI. Its Electron app lives in
`gui/` (TypeScript, React, dockview, xterm) and its Go side in `internal/gui`.
The Go client launches Electron and serves it one WebSocket on loopback.
The renderer uses that connection to call `FleetService` by name and access
local terminals, port forwards, the browser and the microphone. The renderer
has no Node.

```bash
make gui-check   # typecheck and vitest
make gui         # build into internal/gui/assets/dist, which go build embeds
make gui-types   # regenerate gui/src/api/proto.gen.ts after a .proto change
```

Go builds and tests work without `make gui`. In that case, `fleet` and
`fleet gui` report the missing GUI, and `fleet tui` still opens the terminal UI.
For development, set `FLEET_GUI_APP` to an unpacked build (`gui/dist`) and
`FLEET_ELECTRON` to an Electron binary.

```bash
(cd gui && npm ci && npm run build)
FLEET_GUI_APP=$PWD/gui/dist FLEET_ELECTRON=$PWD/gui/node_modules/.bin/electron go run ./cmd/fleet -f
```

The Electron version is in `gui/package.json` and, with the checksums of its
downloads, in `internal/gui/electron`; a test keeps the two equal. The editor
panels' code-server release is pinned, with its checksums, in
`internal/codeserver`.

### The renderer in a browser

`TestEditorDemo` (`internal/gui/bridge/editor_demo_test.go`) serves the built
renderer to an ordinary browser, talking to the real bridge over a stand-in
daemon with made-up state: no fleetd, instances or agents. It is skipped unless
`FLEET_GUI_DEMO` names a folder and `FLEET_GUI_DEMO_APP` the build
(`gui/dist/renderer`); it writes the page's address to `url` there, waits for a
file `done`, then writes the fleet's saved workflows to `saved.json`, and all
its settings as they started and ended, with the number of settings writes, to
`settings.json`. `FLEET_GUI_DEMO_WORKFLOWS` and `FLEET_GUI_DEMO_TRIGGERS` name
JSON lists of workflows and triggers the fleet starts with. Drive it
by hand or from a browser script, for example in a throwaway
`mcr.microsoft.com/playwright` container. `FLEET_GUI_DEMO_PLUGINS` also builds
the plugins of its home and runs the plugin registries' update checks, as the
app does. `FLEET_GUI_DEMO_RUNS` serves run
snapshots, such as those `FLEET_WORKFLOW_E2E_RUNS` makes
`TestWorkflowDecisionLaunchesOnlyTheChosenBranch` write, and
`FLEET_WORKFLOW_E2E_DEFINITION` makes that test run a `saved.json` workflow.

The desktop session walkthrough runs the built renderer and noVNC in headless
Chrome with a synthetic Fleet daemon and a small RFB server. It checks the
session picker, install progress, independent desktops, reconnects, panel
size changes, cursor shapes, keyboard capture, clipboard shortcuts, fullscreen mouse capture
and the accelerator setting. It saves screenshots and the observed requests
in the output directory. An optional final argument selects the keyboard
mapping (`linux`, `darwin` or `win32`). Run it after `make gui` with Node 24
or newer.

```sh
node gui/scripts/desktop-sessions/walkthrough.mjs google-chrome gui/dist/renderer /tmp/fleet-desktop-proof
```

To check host shortcuts, run `fleet gui` on a Linux desktop with a shortcut
bound to Super. Open a desktop session, click the canvas and press Super.
Only the guest should respond. Press Ctrl+Alt+G, then Super. Only the host
should respond. Try this in a split panel, a pop-out window and full screen.
The walkthrough checks the key events at the RFB server. Only a native test
can also check what the host compositor does.

For the [container integration tests](integration/README.md#desktop-sessions),
choose a disposable Linux image. The tests exercise the package manager,
independent displays, RFB attachment, in-guest resize, clipboard transfers,
reconnect and cleanup. Set `FLEET_DESKTOP_TEST_INPUT=1` on an image with
Python and SDL2 to exercise a fullscreen application that grabs the mouse. A
separate opt-in Linux test provisions a devcontainer with one GPU render
node and checks the effect of enabling and disabling it across rebuilds.

### Terminals in the desktop app

`TestTerminalDemo` (`internal/gui/bridge/terminal_demo_test.go`) is the bridge
over a stand-in daemon whose one instance is the machine it runs on: its session
terminals run fleet's own tmux attach there. It is skipped unless
`FLEET_GUI_TERM_DEMO` names a folder. `gui/scripts/popout-clipboard/drive.mjs`
starts it with Electron, the built app and tmux on an X display of its own, then
selects and pastes with the real pointer and keys, docked, in a window of its own,
back and after that window closed, and reads that display's clipboard. CI runs it
(`gui-popout-clipboard.yml`); it runs the terminals for real, so run it by hand
only in a throwaway container, such as one of `mcr.microsoft.com/playwright`
with `xvfb openbox xdotool xclip x11-utils tmux` and Electron added.

It uses only what it starts, and stops when it cannot tell that it is: an X
server that picks a free display and lets in only the cookie made for it, the
debuggers its own Electron says it listens on (both on port 0, loopback), a
private tmux server, and a private folder and environment it removes at the end.
The bridge runs only the attach to the demo's sessions and the few tmux commands
of a terminal's life; anything else is refused. `--out` must be new or empty, and
gets only `results.json` and pictures of the app's windows.

### Plugins

`internal/gui/plugins` watches `~/.fleet/plugins`, bundles each plugin with
esbuild's Go API into `~/.fleet/gui/plugins` and tells the window, whose side is
`gui/src/plugin`. React, the other shared packages and every module of the app
are not bundled in: a plugin takes the window's own from `globalThis.__fleet`
(`gui/src/plugin/modules.ts`). `make gui` writes what a plugin's author reads, the
source and the list of exports, to `gui/dist/sdk` (`gui/scripts/sdk.mjs`); the GUI
puts it in `~/.fleet/plugins/.sdk` with the guide and the `.proto` files.

`gui/src/plugin/api.tsx` is the module `"fleet"`: an export keeps its name and
meaning while `APIVersion` in `internal/gui/plugins` is the same, and is in the
guide, `internal/admiralskill/PLUGINS.md` (a test checks). The rest of `gui/src`
can be imported too, without that promise.

Plugin registries (`registry.go`, `gitsource.go`, `install.go`, `updates.go`, `discard.go` in
`internal/gui/plugins`) are Git repositories with a `.fleet/registry.json`. The
host's `git` fetches each into a bare cache in `~/.fleet/gui/registries/cache`,
run by argv with only the source's transport allowed, no hooks and no checkout;
the catalog is read by object. An install stages the plugin's files in a hidden
folder of `~/.fleet/plugins`, swaps it in under the manager's lock and writes a
receipt to `~/.fleet/gui/registries/installed`, undoing all of it on failure;
the installed commit stays pinned in the cache, which is what discarding local
changes puts back, after checking the folder is as the user confirmed. The
bridge's `registries.*` methods drive it and push `registries`; the window's side
is `gui/src/panels/registries.tsx`. Their tests make Git repositories in temporary
folders and fetch them over `file://`: nothing of the network or of the user's
own home is used.

This repository is a registry too: `.fleet/registry.json`, and the plugins it
offers in `.fleet/plugins`. A change to one reaches users once it is merged into
`main`, and only with a higher `version` in its `plugin.json`. Check one by
copying its folder into `~/.fleet/plugins` of a throwaway `HOME` and running
`fleet gui plugin check --types` there.

## Integration tests

`integration/run.sh` drives the real binary against real devcontainers and runs
the TUI in tmux (see `integration/README.md`). On a disposable machine, such as
a CI runner, run it directly:

```bash
./integration/run.sh                            # build, then run every test
FLEET_BIN=/path/to/fleet ./integration/run.sh   # reuse a prebuilt binary
```

Inside a fleet instance, which this devcontainer usually is, never run it
directly. The TUI tests bind, unbind and kill on the default tmux server, the
one hosting your own sessions, and the tests create containers and spawn
daemons on your Docker host. Run it in a throwaway QA container
([`qa/env`](qa/env/README.md)) instead, which has its own Docker daemon and tmux:

```bash
CGO_ENABLED=0 go build -o /tmp/fleet-itest/fleet ./cmd/fleet
docker run --rm --privileged --name "fleet-itest-$RANDOM" \
  -v "$PWD":/src:ro -v /tmp/fleet-itest/fleet:/usr/local/bin/fleet-under-test:ro \
  ghcr.io/benjaminbenetti/fleet-man/qa:latest \
  bash -lc 'cp -a /src /tmp/repo && mkdir -p /tmp/fleet-bin &&
    cp /usr/local/bin/fleet-under-test /tmp/fleet-bin/fleet && cd /tmp/repo &&
    FLEET_BIN=/tmp/fleet-bin/fleet FLEET_ITEST_RANGE=0-100 ./integration/run.sh'
```

- The checkout is mounted read-only and copied, so nothing writes into it. The
  binary is copied to a path the qa user owns because `613_server_dev_restart`
  touches it. `CGO_ENABLED=0` keeps it independent of the image's libc.
- `FLEET_ITEST_RANGE=START-END` keeps the tests whose numeric prefix is in
  `[START, END)` (drop it to run everything); `FLEET_ITEST_SKIP` is a
  comma-separated list of test basenames to skip.
- `FLEET_ITEST_RETRIES=N` runs a failed test up to N more times; one that
  passes only on a retry passes, and the summary names it flaky. CI sets 1.
- `749_application_rootless` runs rootless Docker and Podman. An Ubuntu host
  blocks them until `sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0`.
- Shard a full run by starting several containers at once, each with its own
  range and `--name`.
- The image tag is `qa:latest`. After changing `qa/env/`, build and use your own:
  `docker build -t fleet-qa qa/env`.

## Protobuf (`fleetgrpc`)

Generated `*.pb.go` are checked in; regenerate only when the `.proto` contract changes.

```bash
make proto        # regenerate the Go stubs (needs buf)
make proto-check  # lint + compile the contract, no codegen
```

## Kubernetes (minikube)

The cluster is off by default to save memory. Once on, `minikube` is the current
kubectl context.

```bash
.devcontainer/minikube.sh on    # start/resume (extra args go to `minikube start`)
.devcontainer/minikube.sh off   # stop, keeping state
.devcontainer/minikube.sh status
```

### Dev loop

Unit tests never need a cluster. Use the devcontainer's minikube for hands-on
work, and a private cluster in a QA container for integration tests:

1. Turn the cluster on and work in a namespace of your own, deleting it when
   you're done:

   ```bash
   .devcontainer/minikube.sh on
   kubectl create namespace fleet-dev-$USER && kubens fleet-dev-$USER
   k9s                                  # watch pods while you work
   kubectl delete namespace fleet-dev-$USER
   ```

2. Give integration tests that need a cluster a private one: add
   `FLEET_QA_START_MINIKUBE=1` to the QA container recipe above. Its entrypoint
   starts a minikube on the container's own Docker daemon and waits for the
   node, so tests never touch the dev cluster or each other.
   `FLEET_ITEST_BACKEND=kubernetes` then runs the suite on it: only the tests
   marked `# itest: k8s`, against the current context (`minikube`) unless
   `FLEET_ITEST_CLUSTER` names another (see `integration/README.md`):

   fleetd serves its pods the pod build of the same source, so build that
   beside the binary (in the same tree state) and name it with
   `FLEET_POD_BINARY_<ARCH>`; `FLEET_POD_TMUX_<ARCH>` names the tmux bundle
   (`make pod-tmux`) for images without tmux:

   ```bash
   CGO_ENABLED=0 go build -o /tmp/fleet-itest/fleet ./cmd/fleet
   make fleet-pod POD_ARCHES=amd64 POD_BIN_DIR=/tmp/fleet-itest
   docker run --rm --privileged --name "fleet-itest-$RANDOM" \
     -e FLEET_QA_START_MINIKUBE=1 -e FLEET_QA_MINIKUBE_FLAGS="--memory=6g --cpus=4" \
     -e FLEET_ITEST_BACKEND=kubernetes \
     -e FLEET_POD_BINARY_AMD64=/tmp/fleet-bin/fleet-pod-linux-amd64 \
     -v fleet-qa-minikube:/home/qa/.minikube/cache \
     -v "$PWD":/src:ro -v /tmp/fleet-itest:/usr/local/fleet-bin:ro \
     ghcr.io/benjaminbenetti/fleet-man/qa:latest \
     bash -lc 'cp -a /src /tmp/repo && mkdir -p /tmp/fleet-bin &&
       cp /usr/local/fleet-bin/* /tmp/fleet-bin/ && cd /tmp/repo &&
       FLEET_BIN=/tmp/fleet-bin/fleet ./integration/run.sh'
   ```

   The cluster adds about a minute to startup. The `fleet-qa-minikube` volume
   keeps minikube's ~900 MB of downloads between runs; warm it with one run
   before starting several containers at once, and cap each one's cluster with
   `FLEET_QA_MINIKUBE_FLAGS`. To look inside a running one:
   `docker exec -it <name> kubectl get pods -A`.

   - The two builds must report one version, so make both the same way. In a
     git worktree the copy's `.git` names a folder outside the container, and a
     build there fails to stamp it ("error obtaining VCS status"): build both
     on the host as above, or both in the container with
     `GOFLAGS=-buildvcs=false`.
   - Tests whose images have no tmux (`804_k8s_restricted_bundled_tmux`) need
     `FLEET_POD_TMUX_AMD64` as well: `make pod-tmux POD_ARCHES=amd64
     POD_BIN_DIR=/tmp/fleet-itest`, then
     `-e FLEET_POD_TMUX_AMD64=/tmp/fleet-bin/fleet-tmux-linux-amd64.tar.gz`.
   - `FLEET_ITEST_ARTIFACTS=<dir>` keeps each failed test's `fleet.log`,
     `state.json` and the cluster's objects, events and pod logs there.

### Nightly jobs

`.github/workflows/nightly-k8s.yml` runs `integration/nightly/*.sh`, each of
which makes its own throwaway cluster, runs itests or Go tests on it, leaves
its measurements and failure dumps in `$FLEET_NIGHTLY_OUT/<job>/` and deletes
the cluster (`integration/README.md` "Nightly jobs" lists them). Run one
locally in a QA container without `FLEET_QA_START_MINIKUBE` (the job starts
its own clusters), with the binaries built as above and an output folder:

```bash
docker run --rm --privileged --init --name "fleet-nightly-$RANDOM" \
  -v "$PWD":/src:ro -v /tmp/fleet-itest:/usr/local/fleet-bin:ro \
  -v /tmp/fleet-nightly:/out -e FLEET_NIGHTLY_OUT=/out \
  -v fleet-qa-minikube:/home/qa/.minikube/cache \
  ghcr.io/benjaminbenetti/fleet-man/qa:latest \
  bash -lc 'cp -a /src /tmp/repo && mkdir -p /tmp/fleet-bin &&
    cp /usr/local/fleet-bin/* /tmp/fleet-bin/ && cd /tmp/repo &&
    FLEET_BIN=/tmp/fleet-bin/fleet FLEET_POD_BINARY_AMD64=/tmp/fleet-bin/fleet-pod-linux-amd64 \
    FLEET_POD_TMUX_AMD64=/tmp/fleet-bin/fleet-tmux-linux-amd64.tar.gz \
    ./integration/nightly/kind-multinode.sh'
```

What a job takes: `kind-multinode` three 4 GB nodes, `kind-nfs` two,
`scale 100` a 12 GB node (`scale 300` about 28 GB), the others one 6-8 GB
minikube (`bench` and `netem` measure: run them on a quiet machine), `selinux-k3s` a 6 GB virtual machine (it needs `/dev/kvm` and,
in the QA container, `sudo apt-get install -y qemu-system-x86 qemu-utils
cloud-image-utils` first; mount a folder on disk at `FLEET_NIGHTLY_CACHE`
for the ~600 MB image and at `FLEET_NIGHTLY_VM_DIR` for the VM's disk).
`FLEET_NIGHTLY_KEEP=1` keeps the cluster for a look afterwards.

The QA image pins kubectl, minikube, kind and k3s; `qa/env/README.md` covers
multi-node kind and k3s clusters.

### Live tests against a cluster

Go tests that need a real cluster are gated by an environment variable, so
`go test ./...` stays cluster-free. Each makes its own `fleet-it-*` namespaces
and deletes them:

```bash
FLEET_KUBE_TEST_CONTEXT=minikube go test -count=1 -run Live ./internal/...
FLEET_CONFORMANCE=kubernetes:minikube go test -count=1 ./internal/backend/conformance/
```

`FLEET_KUBE_TEST_IMAGE` picks the dev image the backend's live tests run and
`FLEET_TEST_TMUX_BUNDLE` a tmux bundle for it. The preflight probes and the
cache runtime have gates of their own, each naming a context
(`FLEET_PREFLIGHT_STORAGE_LIVE`, `FLEET_PREFLIGHT_SHARE_LIVE`,
`FLEET_PREFLIGHT_NETWORK_LIVE`, `FLEET_KUBERT_LIVE`; the test's skip message
says what else it needs). The pod seed's and pod-init's root tests skip
unless run as root: `go test -c` the package and run the binary under
`sudo FLEET_PODSEED_REQUIRE_ROOT=1`, which turns a skip into a failure.
`FLEET_PODINIT_DOCKER=1` runs pod-init as PID 1 in a docker container.

fleetd serves pods only a pod build of exactly its own source (`make
fleet-pod`, or `FLEET_POD_BINARY_<ARCH>`): `-trimpath` drops the version a
release daemon checks, so such a build is refused. After `make dist`, `make
check-binstore` checks that each daemon build serves the pod builds beside
it.
