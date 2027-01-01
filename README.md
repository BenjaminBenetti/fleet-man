# fleet-man

Fleet manages coding agents in isolated devcontainers from a desktop GUI, TUI, or CLI. The `fleet-admiral` skill, added to Claude Code on install, helps coordinate parallel development.

![Fleet Explorer on the left, two terminals running a station report and decoder tests above a wide telemetry replay terminal, and Inspector on the right](docs/gui/terminals.png)

## Customize Anything

![A fluffy 3D cat in a local Fleet plugin, docked between Explorer and Inspector](docs/gui/cloud-cat.webp)

## What problem does `fleet` solve? 

I made this tool to solve my own problem, and hopefully yours as well. 
I wanted a tool that allowed the following.

1. Running unlimited parallel agents that don't step on each other. I mean 
this in a way beyond the `git worktree` I don't want ports to step on each 
other, I don't want one agent deleting the whole computer to step on another agent. I want full isolation. 
2. Use my claude code (or any agent you want) subscription at the subscription 
price! Many similar tools exist to this, but require you to pay API rates. This 
tool just uses terminals so you will never need to pay API rates.
3. Not need to constantly setup new environments for agents. Environments need 
automated setup.
4. Give me a one screen dashboard to manage all my agents, including knowing 
when they need attention.

`fleet` solves all these problems. I use it every day. A few other senior developers at my company use it every day. You should use it every day! 


## Contents

- [Install](#install)
- [Usage](#usage)
- [TUI Keybindings](#tui-keybindings)
- [Desktop GUI](#desktop-gui) — everything the TUI does, in dockable windows with drag and drop
- [Desktop sessions](docs/gui/desktops.md) — run Linux desktops inside an instance and optionally attach a GPU
- [MCP Server](#mcp-server)
- [Remote MCP](#remote-mcp) — expose MCP & gRPC to remote agents via a fleet gateway
- [Kubernetes](#kubernetes) — run instances as pods on a cluster
- [Microphone](#microphone) — talk to the agents in your instances (voice input in a container)
- [Audio output](#audio-output) — hear instance audio on a connected client
- [Themes](#themes) — color themes for the TUI (Gruvbox, Catppuccin, Tokyo Night, Solarized)
- [Claude Code status mod](#claude-code-status-mod) and [Codex footer](#codex-in-fleet) — which instance you’re in and which agents are working
- [Your SSH agent on a remote fleet](#your-ssh-agent-on-a-remote-fleet) — your keys go with you to remote fleets, like `ssh -A`
- [Environment Variables](#environment-variables)
- [Requirements](#requirements)
- [Development](#development)
- [Windows / WSL Setup](#windows-wsl-setup)
- [Devcontainer Customizations](#devcontainer-customizations)
- [Fleet Launch (in-instance TUI)](#fleet-launch-in-instance-tui)
- [Devcontainer BuildKit](#devcontainer-buildkit)
- [Devcontainer UID Rewrite](#devcontainer-uid-rewrite)

**Deep-dive docs** (in [`doc/`](doc/)):

- [The Fleet Gateway](doc/gateway.md) — how the reverse tunnel relays both MCP and gRPC to your daemon
- [Fleet on Kubernetes](doc/kubernetes.md) — clusters: setup, settings, storage, sync, and the trust model

## Install

```bash
sudo curl -sL https://raw.githubusercontent.com/BenjaminBenetti/fleet-man/main/install.sh | sh
```

To install a specific version:

```bash
sudo curl -sL https://raw.githubusercontent.com/BenjaminBenetti/fleet-man/main/install.sh | sh -s -- --version v0.2.0
```

## Usage

Run `fleet` to open the desktop GUI or bring its window to the front.
`fleet gui` is an alias. Use `fleet tui` for the terminal UI, including
over SSH or on a machine without a display.

```bash
# Open the desktop GUI
fleet

# Open the terminal UI in tmux
fleet tui

# Spawn instances from the current repo
fleet up agent-1
fleet up agent-2

# Stop and restart an existing instance without removing it
fleet stop agent-1
fleet start agent-1

# List instances
fleet ls

# Exec into an instance
fleet exec agent-1 bash

# Open VS Code on an instance
fleet code agent-1

# Launch the in-instance link/app grid (run inside an instance)
fleet launch

# View logs
fleet logs agent-1

# Rebuild an instance's container in place (e.g. after editing devcontainer.json)
fleet rebuild agent-1

# Remove an instance
fleet down agent-1

# Remove a fleet and all its instances
fleet destroy my-project

# Spawn from anywhere with explicit repo
fleet up agent-1 --repo git@github.com:org/my-project.git

# Run an instance on a Kubernetes cluster (see Kubernetes below)
fleet cluster add my-context -n fleet
fleet up agent-4 --cluster my-context

# Reference an existing fleet from anywhere
fleet up my-project/agent-3

# Fleet a local directory instead of a git remote: file:// marks a TEMPLATE dir
# that is copied (not cloned) into every new instance. A local path has no repo
# name, so the fleet must be named explicitly (the TUI prompts for it).
fleet up scratch/agent-1 --repo file:///home/me/scratch-project

# Configure automation: agents (workers) and triggers (what fires them)
fleet agent create my-project nightly-builder --system-prompt "Build and report"
fleet trigger create my-project nightly --agent nightly-builder --cron "0 0 * * *" --prompt "Run the nightly build"
# A 'bash' trigger polls a command on its cron and fires only when it exits 0
# (stdout becomes the event payload) — for sources without a webhook
fleet trigger create my-project new-issues --type bash --agent triager --cron "*/5 * * * *" \
  --script 'gh issue list --label needs-triage --json number -q ".[].number" | grep -q .' --prompt "Triage the new issues"
fleet agent list my-project
fleet trigger list my-project
fleet trigger logs my-project nightly   # inspect a trigger's recorded firings

# Virtual microphone (enable it under Settings -> Microphone first)
fleet mic devices                       # this machine's capture devices
fleet mic sources                       # every connected client's capture devices (* = the one recorded)
fleet mic attach                        # provide the microphone without a TUI open (records the Settings device; --device overrides)
```

## Agent state and container lifecycle

Enabling a fleet's **Claude Code mount** shares `~/.claude` and the separate
home config `~/.claude.json`. In each eligible Git checkout, Fleet
creates a regular, Git-excluded `.claude/settings.local.json` owned by the
remote user. Fleet synchronizes that file between instances of the same
project, including saves that replace the file; edits made in two
instances at once merge. Both MCP approvals and rejections survive rebuild
and recreation, and instances from older Fleet versions join on their own. Other project settings and hooks
belong to the checkout. This works on devcontainer and on both Kubernetes
storage tiers. Kubernetes still keeps a login per cluster and fleet.
See [project settings and migration](doc/project-settings.md)
and [Kubernetes shared folders and logins](doc/kubernetes.md#7-shared-folders-logins-and-sync).

Enabling a fleet's **Codex mount** shares `~/.codex` and installs Codex in each
instance. Creation and rebuilds also configure Codex's default permissions for
[automatic approval review](https://learn.chatgpt.com/docs/sandboxing/auto-review)
("Approve for me"): `approval_policy = "on-request"`,
`approvals_reviewer = "auto_review"`, and `sandbox_mode = "danger-full-access"`
(the instance is the sandbox, so Codex's own is off).
These three top-level settings are reset on every create/rebuild of any instance
in the fleet, including when Codex is already installed in the image. Use a named
Codex profile for a different permission mode; other settings and named profiles
are preserved. Configuration requires `flock` (provided by util-linux or BusyBox
on Linux). Fleet keeps a `.fleet-codex.lock` file in the shared Codex home to
coordinate provisioning. Auto-review handles eligible approval requests; actions
it rejects may still need your input.

Codex's Linux workspace sandbox requires working bubblewrap/user namespaces
inside the container. Standard unprivileged Fleet instances may be unable to
create these namespaces; this reproduces with Fleet's own integration fixture,
so Codex's workspace sandbox may be unavailable even when installation and
configuration succeed. If Codex then requests approval to run outside its sandbox,
eligible requests go to automatic review instead of the user. See the
[Codex container sandbox guidance](https://learn.chatgpt.com/docs/agent-approvals-security).
Fleet configures the approval mode but does not change the container's security
options.

Fleet runs the devcontainer's `postStartCommand` during creation and after each
stop/start cycle. Starting an already running instance does not repeat it.
Restart hook failures are logged while the container remains running.

### Codex in Fleet

Fleet installs Codex lifecycle hooks when it creates, rebuilds, clones or
starts an instance. The Fleet TUI and automation monitor show a submitted
turn as working, an approval request as waiting, and a completed or
interrupted turn as waiting for the next prompt. A working thread keeps the
instance working while a sibling thread is idle. Exiting the CLI clears the
agent indicator even when Codex's background app server stays up.

Start an existing instance again or rebuild it to install the integration.
Fleet registers managed hooks in `/etc/codex/hooks.json` when the instance
administrator controls the Fleet executable and system configuration, and
Fleet can install them as root. On user-owned or rootless installations,
open `/hooks` in Codex and review Fleet's user hooks.
Codex versions without hook support continue to use tmux activity detection.

**Fleet footer.** In Codex 0.172.0, enable **Custom status line** in
`/experimental`, restart Codex, then open `/statusline` → **Choose a status
line provider** → **Fleet status**. It shows the fleet and instance, live
working and idle counts, the most recent stop in another instance, and Fleet
MCP availability.
Counts appear after a fresh daemon heartbeat while a Fleet TUI is connected.
The **Settings → Agent Status Lines → Fleet status mod** toggle controls
the data for both clients. The footer uses the instance's control directory
and works independently of the fleet's **Fleet MCP** toggle. If the instance
uses user hooks, register the local display provider with
`codex mcp add fleet_status -- /usr/bin/fleet codex-footer` before selecting it.

**Automation.** In a fleet with Codex enabled and Claude Code disabled, new
automation agents default to an interactive Codex session. The agent's system
prompt becomes Codex developer instructions and the trigger supplies its
initial user prompt. An explicit launch command takes precedence.

## Workflows

Open **Automation → workflows** to build a graph in the right pane, or apply its YAML with `fleet workflow apply`. **Export** writes a workflow to a file with the agents its stages run and the triggers that start it; **Import** (or `fleet workflow import`) adds them to a fleet, reusing the agents and triggers it already has, and lets you run the stages with your own agents and choose which triggers to add. Click a stage’s **[+]** and its destination, or drag between them. Fleet uses the source stage’s name as the input key. Click that key on the receiving stage to rename it. **Decision** adds finish or loop-back rules. Stages that read the trigger payload start together, several agents can consume the same output, a join waits for every named input, and a decision can send feedback to an earlier stage for a bounded number of revisions. Start runs manually or from an existing trigger with `--workflow`. Inspect the saved inputs, outputs, and decisions using `fleet workflow inspect` or **H** in the graph editor, and stop a run with `fleet workflow stop`, **Stop** in the GUI or **S** in the TUI. In the desktop GUI, a **decision node** routes on any field of an agent's result to one of several stages, a finish, or a bounded return, and tells that agent each choice and what it does; each stage can also carry **instructions** of its own, apart from its agent's system prompt. The GUI editor also adds agents in a dialog over the graph, and assigns or adds the workflow's triggers, which are saved with it. A run's stages share **one instance**, each in a tmux session of its own, so they start without waiting for a new instance and work in the same workspace; turn **Single instance** off (`instance_per_stage: true`) to give each stage its own. A workflow's **memory limit** (`memory_limit_gb`, none by default) makes new runs, and stages that need a new instance, wait while its own active runs use more memory than it allows. Each stage may take 12 hours unless the workflow sets a **stage timeout** of its own (`stage_timeout_minutes`). A **Notify** stage sends you a desktop notification, often on one case of a decision; the GUI's bell counts the ones you have not read and opens the runs that sent them. A **Start workflow** stage starts another workflow of the fleet with its inputs, and does not wait for it. [Where stages run](docs/workflows/instances.md) · [Notify stages](docs/workflows/notify.md) · [Start stages](docs/workflows/start.md) · [Decisions and stage instructions](docs/workflows/decisions.md) · [Agents and triggers from the editor](docs/workflows/editor-agents-triggers.md) · [Export and import](docs/workflows/import-export.md) · [TUI walkthrough with screenshots](docs/workflows/walkthrough.md) · [Runnable workflow examples](plan/examples/README.md)

![The pull request workflow runs Inspect and Verify in parallel, then routes the verdict to approval or revision](docs/gui/workflow.png)

## TUI Keybindings

| Key | Action |
|-----|--------|
| `j/k` | Navigate |
| `space` | Expand/collapse fleet |
| `enter/e` | Exec into instance (on a failed or parked ☸ instance: what happened, what to do) |
| `s` | Stop/start instance |
| `o` | Open instance in new terminal |
| `a` | Add an instance on a fleet, or create a session on an instance |
| `Ctrl+T` (New session) | Switch between Terminal and Desktop. Use Tab or Shift+Tab to cycle choices. |
| `Enter`, `r`, `d` (desktop session) | Open in Fleet GUI, rename, or delete |
| `n` | New fleet |
| `d` | Delete instance/fleet |
| `c` | Open VS Code |
| `R` | Rebuild instance (preserves workspace); retries a failed cluster create or rebuild |
| `L` | View logs (instance logs, or a selected trigger's event logs in the automation view) |
| `→/l`, `←/h` | Select / deselect the PR-status auto tag |
| `enter` (on PR status) | Open the PR in a browser |
| `s` (on PR status) | Ship the selected PR in a `ship` session. Claude Code receives `/ship <PR URL>`. In a Codex-only fleet, Codex receives the PR URL and shipping request as its initial prompt. The session is blue while shipping and green once merged. |
| `A` | Switch armada (remote fleet) |
| `r` | Refresh |
| `q` | Quit |

## Desktop GUI

`fleet` and `fleet gui` open the same desktop window. The GUI supports everything
the TUI does, including fleets, instances and their sessions, automation and
workflows, port forwards, clusters, the armada and every setting. You can run
`fleet tui` alongside the GUI. Both use the same daemon and share sessions and
pane layouts.

![VS Code and a terminal docked side by side in Fleet, with the nightly report’s Python source, output, and passing tests](docs/gui/workspace.png)

- **[Desktop sessions](docs/gui/desktops.md).** Expand a running instance and
  choose **New session → Desktop**. Fleet installs the selected environment
  on first use. Each new session gets its own display, even if you choose
  the same environment twice. Closing a tab leaves the desktop running.
  For GPU access, turn on **Attach an accelerator** under the fleet's
  **Settings → Instances**, then create or rebuild an instance.
- **Docking.** Every view is a panel: drag its tab to split, stack or float it,
  or pop it out into a window of its own. Arrangements are kept per daemon, and
  can be saved under a name (`Ctrl+Shift+P` → *Save layout…*). Right-click a
  tab → *Rename…* to give it another name until the GUI quits.
- **[Application](docs/gui/application.md).** Right-click an instance →
  *Application* to see its Docker containers, Compose projects, Kubernetes
  workloads and listening processes. Click a failure to see what went wrong,
  read logs from the previous run or restart a container or local workload.
  By default, Fleet starts collecting telemetry on first open. Follow a request across
  services with **Traces**, or click a connection for call rates and latency.
  Switch to **List** for a compact view with problems at the top.
- **[File browser](docs/gui/files.md).** Right-click an instance → *File
  browser*, or choose it from the **+** menu. The panel follows the active
  instance and opens in its workspace. Press Space to preview a file. Copy
  and paste or drag files between folders and your desktop file manager.
- **Drag and drop.** Drag a fleet name onto another fleet in Explorer to reorder
  them. The GUI remembers the order for each daemon. Drag an instance or a
  session to where it should open, a pane to another place or session, an agent
  onto a workflow or a trigger, and layouts, triggers and remotes into order.
  Drop files on a terminal or an instance to copy them in.
- **Images for agents.** Paste a screenshot (`Ctrl+V` or `Ctrl+Shift+V`) or drop
  an image on a terminal, and the coding agent in it gets it as an attachment.
  Shells and editors keep their own `Ctrl+V`.
- **Images from agents.** What programs draw with Kitty graphics shows in the
  terminal, such as Codex's image previews and pets. It needs tmux 3.4 or later
  in the instance; *Settings → Appearance → Images from programs* turns it off.
- **Themes.** 64 of them — Graphite, Gruvbox, Catppuccin, Tokyo Night, Solarized,
  Nord, Dracula, Rosé Pine, Kanagawa, Everforest, GitHub and more — plus separate
  light and dark choices that follow the system (`Ctrl+Shift+T`).
- **Keys.** `Ctrl+Shift+P` opens the command palette, which finds every
  instance, session and action. The explorer takes the TUI's keys. `Ctrl+/` lists
  them all.
- **VS Code in a panel.** *VS Code* (`c`) opens VS Code for the web
  ([code-server](https://github.com/coder/code-server)) on the instance's folder
  in a panel, as many as you like. The daemon downloads the pinned release once
  (about 250 MB, checked against its checksum) to `~/.fleet/cache/code-server`
  and copies it into each instance, whose settings and extensions are its own.
  It needs a glibc image (not Alpine) and stops after 15 idle minutes, starting
  again on the next use. *VS Code (desktop)* opens the desktop app, as the TUI
  does.
- **Your own panes.** [Plugins](#gui-plugins) add panes that use the app's own
  components and data.

The command returns once the window is open (`-f` stays attached); running it
again raises the open window. Electron is downloaded, checked against a pinned
checksum, to `~/.fleet/gui` the first time. The GUI honors `FLEET_GATEWAY`,
`FLEET_SSH` and `FLEET_SERVER` as the TUI does. It logs to
`~/.fleet/logs/gui.log`.

### GUI plugins

A plugin is a folder of `~/.fleet/plugins` with one or more panes: React
components that run inside the GUI. They use its components, theme and live
data, follow and change the active instance through signals, call the daemon,
run commands in instances and dock like any other panel.

The quickest way to one is *Create pane…*, in a tab bar's `+` menu and under
*Settings → Plugins*. It starts a coding agent of this machine (Claude Code, Codex,
…) beside your work, with the Fleet Admiral skill loaded: tell it what the pane
should show, and watch it take shape as the agent saves. *Settings → Plugins*
lists the plugins, what is wrong with one, and edits, turns off or deletes them.

To share plugins, *Export…* in a plugin's menu, or *Export all…*, saves a zip file
that *Import…* takes in on another machine. It holds a plugin's folder, with the
npm packages it uses but no hidden files, and nothing that the plugin stored.
*Import…* also takes other zip files with plugins in them, such as GitHub's of a
repository. A plugin that it replaces moves to `~/.fleet/plugins/.trash`.

A plugin registry is a Git repository that offers plugins: a `.fleet/registry.json`
and a folder of `.fleet/plugins` for each. *Settings → Plugin Registries* adds one
by its address and installs its plugins; *Settings → Plugins* then shows an update
of one when its registry has a newer version, to install with a click. Fleet's own
repository is one, `https://github.com/BenjaminBenetti/fleet-man.git`, with
*Feature Manifests* (Markdown descriptions of features, each reconciled by running
its fleet's workflow with it) and *Fidget* (a fidget spinner to flick while the
agents work). The [guide](internal/admiralskill/PLUGINS.md#plugin-registries) says
how to publish one.

```bash
fleet gui plugin new my-pane        # a pane that works, to start from
fleet gui plugin check --types      # what is wrong with the plugins
fleet gui plugin open my-pane       # open its pane in the running GUI
fleet gui plugin shot my-pane       # the same, and save a picture of it
```

Nothing has to be installed or built: the GUI bundles a plugin as it changes and
swaps it in. The [guide](internal/admiralskill/PLUGINS.md) to writing one is also
at `~/.fleet/plugins/.sdk/GUIDE.md`, beside the GUI's source and the daemon's
protobuf contract. A plugin has all the rights of the GUI, which are yours: use
only those you trust.

## MCP Server

The fleet daemon also runs an [MCP](https://modelcontextprotocol.io) server over
Streamable HTTP, so AI agents (and any MCP client) can drive fleet
programmatically. It starts automatically with the daemon — no extra command.

- It binds `127.0.0.1:6012`, or the next free port if 6012 is taken.
- The active port is written to `~/.fleet/mcp.port`, so clients can discover the
  endpoint. The URL is `http://127.0.0.1:<port>`.
- Requests must carry `Authorization: Bearer <token>`, where the token is read
  from `~/.fleet/mcp.token`. The loopback port is reachable by any local user,
  so the token (file mode `0600`, same-user only) is the access boundary —
  matching the daemon's unix socket. The token is generated once and reused
  across restarts.

Launching the Fleet TUI or desktop GUI installs the **Fleet Admiral** skill
and registers the local `fleet` MCP server for agents on this machine.

- **Claude Code** gets the skill in `~/.claude/skills/fleet-admiral` and the
  user-scope server entry in `~/.claude.json`.
- **[Yap Man](https://github.com/BenjaminBenetti/yap-man#skills-and-mcp-servers)**
  gets the skill in `~/yap/skills/fleet-admiral` and the server in
  `~/yap/mcp/fleet.json` (mode `0600`). Fleet detects Yap Man by its GNOME
  extension, private agent directory, or either of the `~/yap/skills` and
  `~/yap/mcp` folders. Its thinking agent loads the files when computer
  control starts. If it's already on, turn it off and back on.
  **Settings → Fleet MCP → Yap Man** (under **Remote access** in the GUI)
  shows whether the skill and local server entry are ready for that session.
  Fleet preserves Pi's tool exposure rules on updates. If you disable the
  `fleet` server or define it in another file, Fleet leaves it alone.

On launch, Fleet checks the saved MCP configuration against the daemon's
port and existing token. If the port has changed, Fleet updates the URL.
Registration runs in the background and is skipped when `FLEET_GATEWAY`, `FLEET_SSH` or
`FLEET_SERVER` points Fleet at a remote daemon. For a remote connection,
use the Public MCP URL in settings (see [Remote MCP](#remote-mcp)).

For convenience the server also writes `~/.fleet/mcp.env` (mode `0600`) with the
endpoint as shell exports, and wires `~/.bashrc` to source it, so new shells get:

```bash
FLEET_MCP_PORT=6012
FLEET_MCP_URL=http://127.0.0.1:6012
FLEET_MCP_TOKEN=<token>
```

An MCP client config (`mcp.json`) can then reference them directly:

```json
{
  "mcpServers": {
    "fleet": {
      "type": "http",
      "url": "${FLEET_MCP_URL}",
      "headers": { "Authorization": "Bearer ${FLEET_MCP_TOKEN}" }
    }
  }
}
```

(zsh users: add `[ -f "$HOME/.fleet/mcp.env" ] && . "$HOME/.fleet/mcp.env"` to
`~/.zshrc`.)

Tools mirror the non-interactive CLI: `fleet_list`, `fleet_status`,
`fleet_version`, `fleet_logs`, `fleet_up`, `fleet_start`, `fleet_stop`,
`fleet_down`, `fleet_destroy_fleet`, `fleet_clone`, `fleet_rebuild`,
`fleet_job_status`, `fleet_exec`, `fleet_copy` (`fleet copy`, run by the daemon:
the bytes never pass through MCP, and a non-instance path is on the daemon
host), `fleet_restore_backup`, `fleet_proto_spec` (the daemon's gRPC contract), the
tmux session tools
`fleet_session_spawn` / `fleet_session_exec` / `fleet_session_read` /
`fleet_session_list`, the automation CRUD tools `fleet_automation_list`,
`fleet_workflow_apply` / `fleet_workflow_delete`,
`fleet_agent_create` / `fleet_agent_update` / `fleet_agent_delete`,
`fleet_trigger_create` / `fleet_trigger_update` / `fleet_trigger_delete`, and
`fleet_trigger_logs` (mirroring the `fleet agent` and `fleet trigger` CLI
commands), the custom-mount tools `fleet_mount_list` / `fleet_mount_set` /
`fleet_mount_delete` (`fleet mount`), the fleet tools
`fleet_create` (a fleet with no instance yet) / `fleet_settings` /
`fleet_edit` (every setting of the TUI's Edit fleet dialog, which
`fleet_create` and `fleet_up` can also give a fleet they make), and the Kubernetes tools
`fleet_cluster_list` / `fleet_cluster_test` (`fleet cluster ls` / `test`).
Interactive, open-ended commands (`fleet shell`, log following) are intentionally
not exposed.

### Application telemetry for agents

An agent can inspect services inside an instance with five read-only tools.
`fleet_app_summary` groups requests by root operation. A failed span counts
even if the application recovered.
`fleet_app_map` shows service IDs, health and connections. `fleet_app_traces`
filters by service, route, time or error and can show the slowest first.
The summary and the first page for a route highlight values associated with
failures or slow successes, with counts and an example on each side.
A trace ID links the spans in `fleet_app_trace` to the lines in `fleet_app_logs`.

Collection normally starts when someone opens
[Application](docs/gui/application.md). For a fleet that needs history before
anyone opens the panel, enable **Auto-start telemetry** in the fleet's
settings or set `settings.auto_start_telemetry` to `true` with `fleet_edit`.
This starts collection for running instances and resumes it after a daemon
restart. Turning telemetry off in Application for one instance takes priority.
The tools explain when collection is unavailable. They never start it.

### Fleet MCP inside instances

A fleet can also provide these tools to the coding agents running **inside its
instances**, so an agent there can take on work too big for one agent — spin up
more instances, run agents in them, collect what they produce — or act as a
coordinator for all of your fleets. Turn on **Fleet MCP** in the fleet's options
(`e` on the fleet). Off by default; it applies to every instance of that fleet,
however it was created (by you, a clone, or an automation trigger).

- **It is the full fleet MCP, on purpose** — every tool, every fleet. That
  includes tools that reach the host: a `bash` automation trigger runs its
  script on the host as you, a `file://` fleet copies host directories into
  an instance, and `fleet_copy` reads and writes any host path you can.
  Turning it on gives anything running in those instances — an agent, a prompt
  injection of it, the repo's own scripts — host-level access: an agent-escape
  risk you accept by turning it on.
- The daemon serves MCP on a socket in each instance's control directory
  (`/fleet-mounts/control/mcp.sock`); the staged `fleet mcp-bridge` relays it to
  an agent over stdio. No token enters the instance: only instances of a fleet
  with the setting on get the socket, and only that instance's own processes
  can connect.
- Open a new instance shell after enabling Fleet MCP. For Claude Code,
  Fleet loads the bridge and **Fleet Admiral** skill through
  `CLAUDE_CODE_PLUGIN_DIRS`. In Bash, type `codex` as usual. Fleet puts a
  launcher on `PATH` and aliases `codex` to it so it still works when a login
  profile puts `~/.local/bin` first. The launcher passes the bridge to Codex
  for that session. Use `/mcp` in Codex to check that `fleet` is connected.
  The separate `fleet_status` server supplies only the footer.
  Fleet links the skill into `~/.agents/skills/fleet-admiral`
  if that name is available. The launcher checks the socket on each invocation,
  and the next shell removes Fleet's skill link when the setting is off.
- Devcontainer instances on Linux hosts, and Kubernetes instances. An instance
  of a fleet with it on can drive every connected cluster too. Instances an
  agent creates are not cleaned up for it — it is told to `fleet_down` them
  when done.

## Remote MCP

By default the MCP server is loopback-only. To let a **remote** agent drive your
fleet, you can expose it through a **fleet gateway** — a small public relay you
(or someone) runs. Your daemon dials *out* to the gateway (so it works behind
NAT/firewalls) and the gateway routes inbound MCP requests back down that tunnel:

```
agent ──HTTPS──▶ fleet gateway ──reverse tunnel──▶ your fleetd ──▶ local MCP server
```

> ⚠️ **Exposing fleet over the internet:** the bearer token is the only thing gating access (and over gRPC it grants *full* daemon control), and the gateway operator can see your traffic — use a gateway you trust and keep the token secret. See **[The Fleet Gateway](doc/gateway.md)** for the trust model.

### Enable it (in the TUI)

In **Settings → Fleet Remote (MCP)**:

1. Set **Gateway URL** to the gateway's **gRPC** endpoint, e.g.
   `https://gateway.example.com:50051` (this is where the daemon registers and
   dials out — the gateway's `--grpc-addr`, default port `50051`; behind a proxy
   it's whatever host:port routes to that listener). It is *not* the public address
   agents use.
2. Flip **Enable Remote MCP** on.

Once connected, the read-only **Public MCP URL** appears (e.g.
`https://gateway.example.com/mcp/<id>`) — that is the address external tools use.
The line shows the live connection state (connecting / connected / error).

A second, independent toggle — **Enable Remote Fleet** — exposes the daemon's
**gRPC control surface** so a remote `fleet` binary can drive this instance (see
[Remote control](#remote-control-grpc)). Turning it on reveals a **Remote Fleet
via** selector with two transports:

- **Gateway** (the default) — through the same gateway tunnel. With it, a
  read-only **Public GRPC URL** appears under the Public MCP URL (computed by the
  gateway from its `--public-grpc-url` flag) — that value is what you feed
  another `fleet` as `FLEET_GATEWAY`. With the toggle off, fleetd never
  negotiates the gRPC tunnel feature, so the gateway rejects any incoming gRPC
  commands aimed at the daemon.
- **SSH** — no gateway at all. The daemon serves the same token-gated gRPC
  server on a loopback port (shown on an **SSH Listener** row, and recorded in
  `~/.fleet/ssh.port`), and a remote machine reaches it over a plain SSH tunnel
  that *its* fleet daemon maintains — see [Remote control over
  SSH](#remote-control-over-ssh). Nothing is exposed beyond what `ssh user@host`
  already grants.

The toggles are independent: expose MCP, remote control, or both. Only remote
fleet has the SSH transport; MCP and webhooks stay gateway-only.

A third, independent toggle — **Enable Webhook** — exposes this daemon's
**automation webhook** endpoint through the same gateway. With it on, a read-only
**Public Webhook URL** base appears (e.g. `https://gateway.example.com/webhook/<id>`),
served on the gateway's public HTTP listener — no extra gateway flag needed. A
remote system (CI, a SaaS webhook, `curl`) POSTs an event to
`<public-webhook-url>/<name>`, where `<name>` is a [webhook trigger](#automation)
you defined; the gateway relays it down the tunnel and fleetd fires that trigger's
agents if the event passes the trigger's filter (a regex over the body, or a JSON
path/value match). The trigger's create/edit dialog renders its full URL ready to
paste into the remote system. With the toggle off, fleetd never negotiates the
webhook feature, so the gateway 404s the route for this daemon.

A fourth toggle — **Enable Image Registry** (off by default) — serves the images
this daemon builds to Kubernetes clusters whose image **Delivery** is Gateway (or
Auto on a cluster with no registry that is not local), so they need no registry
of their own. Nodes pull `<gateway host>/<registry id>/devcontainer@sha256:…`
over HTTPS, each cluster with its own pull credential that never leaves fleetd
and its namespace. The gateway must run with `--session-key` and an `https`
`--public-url` at the host root; otherwise the row (and the cluster editor's
greyed-out Gateway option) says why it serves nothing. The images go up your
upload link (paced to 80% of it by default) and through the gateway, so a
registry stays the better choice for heavy clusters; `fleet cluster test` checks
the route from the daemon and `--deep` has a pod pull through it. See
[Image delivery](doc/gateway.md#6a-image-delivery-the-v2-route).

### Use it from a remote agent

Point the remote MCP client at the Public MCP URL, with the **same bearer token**
your daemon uses (from `~/.fleet/mcp.token`):

```json
{
  "mcpServers": {
    "fleet-remote": {
      "type": "http",
      "url": "https://gateway.example.com/mcp/<id>",
      "headers": { "Authorization": "Bearer <token from ~/.fleet/mcp.token>" }
    }
  }
}
```

### Running a gateway

The gateway is the same binary: `fleet gateway`. TLS is **optional**: give it a
**publicly-trusted** certificate (e.g. from Let's Encrypt) and it terminates TLS
itself, or omit the cert and run it behind a TLS-terminating reverse proxy (see
[below](#behind-a-tls-terminating-reverse-proxy)).

```bash
fleet gateway \
  --public-url https://gateway.example.com \
  --tls-cert /etc/fleet/tls/fullchain.pem \
  --tls-key  /etc/fleet/tls/privkey.pem
```

| Flag | Default | Purpose |
|------|---------|---------|
| `--public-url` | (required) | External base URL agents use; session URLs are `<public-url>/mcp/<id>`. Scheme (`https`/`http`) must match how the public endpoint is actually served |
| `--public-grpc-url` | (optional) | External base URL of the gRPC endpoint remote `fleet` clients dial, e.g. `https://gateway.example.com:50051`. Daemons that enable **Remote Fleet** are handed `<public-grpc-url>/grpc/<id>` as their **Public GRPC URL** (shown in the TUI, used as `FLEET_GATEWAY`). Unset = no URL is computed |
| `--tls-cert` / `--tls-key` | (optional) | TLS certificate + key (PEM). Provide **both** to serve HTTPS, or **neither** for plain HTTP behind a proxy. A lone cert or key is an error |
| `--public-addr` | `:443` | MCP + `/healthz` listener — HTTP/1.1 (HTTPS when a cert is set, else HTTP) |
| `--grpc-addr` | `:50051` | Native gRPC listener — HTTP/2 (h2c when cert-less, h2 under TLS). Hosts remote `fleet` control **and** fleetd registration. Empty disables both |
| `--max-sessions` | `1024` | Cap on concurrent tunnels |
| `--session-key` | (random per boot) | Secret key signing the session-resume tokens daemons present on reconnect. Set it (or `FLEET_GATEWAY_SESSION_KEY`) so daemons keep the **same session URL across gateway restarts**; left unset, a restart hands every daemon a fresh URL. The image registry route needs it (and an `https` `--public-url` with no path) |

Every flag is also settable via environment variable — `FLEET_GATEWAY_<FLAG>` with
dashes as underscores (e.g. `FLEET_GATEWAY_PUBLIC_URL`,
`FLEET_GATEWAY_MAX_SESSIONS`) — which is handy for configuring the
[Docker image](#run-it-with-docker) in Kubernetes. A flag given on the command
line wins over its environment variable.

Two ports must be reachable: expose `--public-addr` to MCP agents and `--grpc-addr`
to remote `fleet` clients **and your daemons** (they register over it). A
`GET /healthz` on the public listener returns `ok`.

> **There is no separate control port.** fleetd registers and carries its reverse
> tunnel over a long-lived gRPC bidi stream on `--grpc-addr` (HTTP/2), so the whole
> gateway is plain HTTP/HTTP-2 — no raw TCP.

#### Behind a TLS-terminating reverse proxy

Both listeners are **L7** — there's no raw-TCP port anymore, so a standard HTTP/gRPC
ingress fronts the entire gateway:

- **`--public-addr` (MCP, HTTP/1.1)** → a Traefik **HTTP** `IngressRoute` (TLS-terminating).
- **`--grpc-addr` (gRPC, HTTP/2)** → a Traefik **gRPC** route (h2c backend) — see
  [Traefik's gRPC guide](https://doc.traefik.io/traefik/user-guides/grpc/). This one
  carries both remote `fleet` control RPCs **and** fleetd registration (the same
  long-lived bidi stream).

Run the gateway with **no** `--tls-cert`/`--tls-key` (plain HTTP/h2c) and let the
proxy terminate TLS. For example:

```yaml
# MCP — L7 HTTP, TLS terminated at Traefik:
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata: { name: fleet-gateway-mcp }
spec:
  entryPoints: [websecure]
  routes:
    - match: Host(`gateway.example.com`) && PathPrefix(`/mcp`)
      services: [{ name: fleet-gateway, port: 80 }]            # gateway --public-addr
  tls: { secretName: gateway-tls }
---
# gRPC (remote control + fleetd registration) — L7 gRPC, h2c to the backend:
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata: { name: fleet-gateway-grpc }
spec:
  entryPoints: [websecure]
  routes:
    - match: Host(`grpc.gateway.example.com`)
      services: [{ name: fleet-gateway, port: 50051, scheme: h2c }] # gateway --grpc-addr
  tls: { secretName: gateway-tls }
```

Set `--public-url https://gateway.example.com`; the daemon's **Gateway URL** is the
gRPC endpoint, e.g. `https://grpc.gateway.example.com` (or `https://gateway.example.com:50051`
without a proxy). Clients (and daemons) verify TLS against the system roots at the
proxy edge; the proxy speaks plain HTTP/h2c to the cert-less gateway, which can then
bind unprivileged ports and needs no cert.

#### Run it with Docker

Every tagged release also publishes a gateway image to the GitHub Container
Registry, so you don't have to build the binary yourself. It's the same
`fleet gateway`, with the flags passed as `docker run` arguments (or as
`FLEET_GATEWAY_*` environment variables — see the table above):

```bash
docker run -d --name fleet-gateway \
  -p 443:443 -p 50051:50051 \
  -v /etc/fleet/tls:/tls:ro \
  ghcr.io/benjaminbenetti/fleet-man/gateway:latest \
  --public-url https://gateway.example.com \
  --tls-cert /tls/fullchain.pem \
  --tls-key  /tls/privkey.pem
```

Image tags track releases: `:latest` (newest stable), `:X.Y.Z`, and `:X.Y`.
Images are multi-arch (`linux/amd64` + `linux/arm64`). To run behind a
TLS-terminating proxy, drop the `-v .../tls` mount and the `--tls-cert`/`--tls-key`
flags (and a `--public-url http://…` or proxy-fronted `https://…`); the container
then serves plain HTTP.

### Security model

- **No gateway authentication.** Anyone can open a tunnel; the gateway just routes
  bytes. Isolation comes from the **unguessable 256-bit id** in the public URL.
- **The bearer token is the real access boundary.** The gateway forwards the
  `Authorization` header untouched to your loopback MCP server, whose existing
  token check gates every request. Treat the Public MCP URL as a capability, but
  **the token is the secret** — share both only with agents you trust.
- The id in the URL is *not* the reconnect credential: the daemon holds a separate
  secret (never placed in the URL), so a URL holder cannot hijack your tunnel.
- **Session-resume tokens are bearer reclaim capabilities.** Each registration
  returns a JWT signed with `--session-key`; the daemon stores it (mode `0600`,
  next to the secret) and presents it on reconnect, which is what keeps the URL
  stable across gateway restarts. Anyone holding the token can claim that session,
  so guard the signing key like any other server secret.
- The public connection is TLS when the gateway holds a cert (the daemon verifies
  it against the system roots), or when a reverse proxy terminates TLS in front of
  it. Running the gateway itself on plain HTTP is only safe behind such a proxy (or
  on a trusted private network) — never expose a cert-less gateway directly.

### Remote control (gRPC)

The same gateway tunnel can also carry the daemon's **gRPC** API, so a remote
`fleet` client can drive your daemon directly — list/up/down, watch live status,
stream logs, change config, and so on. It rides the **same tunnel** as remote MCP
but has its **own toggle**: flip **Enable Remote Fleet** in Settings → Fleet MCP
(independent of Enable Remote MCP, so you can expose MCP, remote control, or
both). The gateway serves native gRPC on its dedicated `--grpc-addr` listener
(default `:50051`); the client dials it as an ordinary gRPC endpoint and sends the
daemon's session id (the same id as in the MCP URL) as the `fleet-session`
metadata header, so the gateway can route.

Point a `fleet` client at it with two env vars — the URL is the gRPC endpoint plus
the session id. When the gateway runs with `--public-grpc-url`, the settings page
shows this exact value as the **Public GRPC URL** (e.g.
`https://gateway.example.com:50051/grpc/<id>`); otherwise compose it from the
gateway's `--grpc-addr` (or whatever host:port your reverse proxy exposes for
gRPC) plus the session id:

```bash
export FLEET_GATEWAY="https://gateway.example.com:50051/<id>"
export FLEET_TOKEN="<token from ~/.fleet/mcp.token>"   # omit on the same host as the daemon
fleet ls          # …now talks to the REMOTE daemon
```

`FLEET_GATEWAY` takes precedence over `FLEET_SERVER` and the local socket; a remote
endpoint is never auto-spawned, and a daemon/client version mismatch is a hard
error. Use `http://…` instead of `https://…` only when the gateway serves plain
h2c with no TLS in front of it (a trusted private network).

> ⚠️ **Security — this is full remote control.** The bearer token authorizes
> *every* gRPC call, so the **same `~/.fleet/mcp.token` now grants full control of
> your daemon over the internet** — not just the read-mostly MCP tools. The gateway
> terminates TLS, so its operator can see your traffic and token (the same trust
> model as remote MCP). Only enable this with a gateway you run or trust, and treat
> the token as a high-value secret.

> **Note:** `fleet exec` is **not yet supported** over the gateway — it
> currently runs the command on the *client's* host. `fleet shell` and the TUI's
> shells stream the terminal over the daemon's `Exec` RPC and work remotely, as
> does every other RPC.

### Remote control over SSH

If you can already `ssh` to the machine running a fleet, you don't need a
gateway. On that machine, set **Settings → Fleet MCP → Enable Remote Fleet** on
and **Remote Fleet via** to **SSH**. On your machine, register the fleet in
**Settings → Fleet Armada** as an `ssh://` URL — `ssh://user@host`,
`ssh://host:2222`, or an alias from your `~/.ssh/config` — and that's it: no
token to paste, no session id.

Under the hood your **local** fleet daemon owns the connection. When you connect
(or ping) an `ssh://` remote it runs your `ssh` binary — so keys, agents,
`ProxyJump` and every other `~/.ssh/config` setting apply unchanged — to read
the remote's `~/.fleet/ssh.port` and `~/.fleet/mcp.token`, then keeps one
`ssh -N -L` port-forward to that port alive and hands the TUI (and every
`fleet` command or `fleet shell` child started from it) a loopback address to
dial. A remote daemon that has restarted on a new port, or a dropped tunnel, is
noticed on the next connection and rebuilt automatically. If the remote daemon
isn't running at all, the probe starts it for you (it looks for `fleet` on the
remote's `PATH`, then `~/.local/bin`, `~/go/bin`, `/usr/local/bin`).

The daemon has no terminal, so `ssh` runs in **batch mode with strict host-key
checking**: anything that would prompt — a passphrase-locked key with no agent,
say — fails with that reason in the remote's status column instead of hanging.
`ssh` inherits the daemon's environment, so an agent socket must be visible to
it (restart the daemon from a shell that has `SSH_AUTH_SOCK` if it isn't).

**Unknown host keys are your decision, never fleet's.** When a remote's host
key is not in your `known_hosts`, `ssh` refuses it; the daemon then fetches
the host's public keys with `ssh-keyscan` and their SHA256 fingerprints with
`ssh-keygen -lf`, and the TUI shows a prompt — the host and port it reached,
the key type and fingerprint, and the `known_hosts` file it would write to —
wherever the connection came up: the **+ Remote Fleet** connection test, an
Armada switch, a boot with `FLEET_SSH`, or pressing enter on a registered
remote in Settings. Compare the fingerprint with the host's own (on the host:
`ssh-keygen -lf /etc/ssh/ssh_host_*_key.pub`). **Accept** appends exactly that
one line to your `known_hosts` (creating `~/.ssh` / the file with `0700` /
`0600` if needed, never touching other lines) and retries the connection;
**reject** cancels with a status message and writes nothing. The prompt appears
once per key, not once per connection attempt. fleet never passes
`StrictHostKeyChecking=accept-new` (or `no`), and it runs `ssh` with
`UpdateHostKeys=no` so ssh cannot quietly learn the host's other key types
after the fact: no key is trusted without a person seeing its fingerprint.

A **changed** key — the host is known, but presents a different key — is the
man-in-the-middle warning, so it is never offered for acceptance. The
connection fails with a message naming the offending `known_hosts` file and
line reported by `ssh`; verify the host and fix that line by hand. A planned
host-key rotation looks the same to fleet (with `UpdateHostKeys=no` it never
learns new keys in advance), so after rotating a host's keys expect this
message and update the line yourself.

The plain CLI stays non-interactive: `FLEET_SSH=ssh://user@host fleet ls`
against a host with an unknown key fails fast, telling you the key is not
known and pointing you at the TUI (Settings → Fleet Armada) or a one-time
manual `ssh user@host`.

You can also drive an `ssh://` fleet from a plain shell:

```bash
export FLEET_SSH="ssh://user@host"
fleet ls          # resolved through your local daemon's tunnel
```

### Fleet Armada (multiple remote fleets)

Instead of juggling `FLEET_GATEWAY`/`FLEET_TOKEN` by hand, register remote fleets
once in **Settings → Fleet Armada**: press **+ Remote Fleet**, paste the gateway
URL and the remote's bearer token — or just an `ssh://user@host` URL, which needs
no token — and fleet runs a connection test before saving. Each registered
remote shows its transport (`[gtwy]` or `[ssh]`), a live connection status
(pinged while the settings page is open) and a `[ delete ]` button (press twice
to confirm).

The main page's list border carries an **Armada selector**
(`╭─ Armada [ local ] ───╮`). It is part of the normal `j`/`k` (and arrow-key)
navigation — cycle up past the top row to land on it (continuing up wraps to the
bottom of the list) — or jump straight to it with the **`A`** key or a mouse
click. Selecting it opens a dropdown of `local` + every registered remote; pick
one to **switch the TUI live**: the connection, fleet list, sessions, and shells
all retarget to the chosen daemon. Registering a remote never switches to it;
every boot starts on `local` unless `FLEET_GATEWAY`, `FLEET_SSH` or
`FLEET_SERVER` is set, in which case that boot endpoint appears in the dropdown
as `(env)`. The selector and the dropdown badge each remote with its transport —
`╭─ Armada [ desktop ] [ssh] ──╮` — so you always know how you're connected.

Remotes are shown by **hostname** rather than the full URL; if two registered
fleets live on the same host, a gateway remote is disambiguated by the first 8
characters of its session id (`fleet.example.com - 8e7d1f0a`) and an SSH remote
by its `user@host[:port]`.

The registry is stored on your own machine at `~/.fleet/armada.json` (mode
`0600` — it holds bearer tokens) and always round-trips through your **local**
daemon, even while the TUI is connected to a remote fleet.

## Kubernetes

An instance can run as a pod on a Kubernetes cluster instead of on the daemon
host's Docker. It works like any other instance — sessions, shells, file
copies, port forwards, the browser, the microphone, Fleet MCP, automation,
VS Code — with its root on a persistent volume of its own, so installs survive
stops and restarts.

```bash
fleet cluster contexts                   # contexts in fleetd's kubeconfig
fleet cluster add prod-eu -n fleet       # connect one (fleetd creates a missing namespace)
fleet cluster test prod-eu               # every check: ready, limited, or why not
fleet up agent-1 --cluster prod-eu       # create an instance there
```

- **Where it runs from.** The daemon host builds the images (it needs `docker`
  and the devcontainer CLI, as for Docker instances) and holds the kubeconfig
  and its login plugin. Cluster credentials never leave it: a remote TUI or
  CLI, through the gateway or Armada SSH, gets the same control without them.
- **The cluster** needs a Role for fleet's identity in the connection's
  namespace ([the Role](doc/kubernetes.md#2-what-you-need)), and fleet creates
  that namespace when it does not exist (or prints its manifest when it may
  not); `fleet cluster test` lists anything missing.
- **In the TUI**, connect, edit and test clusters in **Settings →
  Kubernetes**. Each cluster is then a Deploy option `☸ <name>` in the New
  instance dialog, which says when the fleet's devcontainer.json will not work
  there (compose, Docker-in-Docker without privileged pods, …). The target you
  pick is remembered by the daemon: `fleet up` and `fleet_up` without
  `--backend`/`backend` use it.
- **What is different.** Shared folders (agent logins, `~/.claude.json`,
  custom mounts) live on a per-fleet volume kept in sync with the daemon host
  within seconds (`fleet sync status|wait|conflicts`); each cluster logs in to
  the agents once per fleet. appPort and `-p` bind 127.0.0.1 on the daemon
  host unless they name an address. Compose devcontainers are not supported.
  Privileged pods (Docker-in-Docker) are off except on local clusters
  (minikube, kind, k3d, Docker Desktop) until you allow them per cluster. On
  an unprivileged pod an out-of-memory kill restarts the whole instance.
- **Recovering.** `enter` on a failed or parked ☸ instance says what happened
  and links the setting that fixes it; `R` (`fleet rebuild`) retries a failed
  create.
- **Trust.** The namespace is the boundary: anyone who can exec into its pods
  is inside your instances, and anyone who can mount its volumes has your agent
  logins. Allowing privileged pods makes the node the boundary.

Everything else — the settings, storage classes and share modes, networking,
Buildkit and the caches, clone and rebuild, automation limits, VS Code over
Remote-SSH, the trust model and the environment variables — is in **[Fleet on
Kubernetes](doc/kubernetes.md)**.

## Microphone

Coding agents are growing voice input — Claude Code's voice mode transcribes what
you say straight into the prompt — but an agent in a devcontainer has no sound
hardware to listen to. Fleet's **virtual microphone** proxies the microphone of
the machine you are sitting at into your instances, over the same gRPC connection
everything else uses. It follows you: drive a remote daemon through a gateway or
SSH and the microphone is the one on your laptop — every machine with a TUI on
the daemon offers its microphones, and you pick which one is recorded.

Turn it on under **Settings → Microphone**:

| Setting | What it does |
|---------|--------------|
| **Enabled** | Off by default. On: new instances get the audio packages at provision time (existing running instances get them the first time the microphone attaches), and each running instance gets a virtual capture device. Off: the virtual microphone is removed; the sound server stays up if audio output is enabled. |
| **Source** | Which microphone to record: a **client** — a machine with a TUI (or `fleet mic attach`) on this daemon — and a capture device on it. `←`/`→` cycles through **Automatic**, this machine's devices, then the devices of every other connected client (the same list as `fleet mic sources`). **Automatic**, the default, records the most recently connected client on its system default. A selected client that is not connected is stood in for by the most recently connected one — on *its* system default — until it returns; a device that is no longer there falls back to the system default. The selection (like **Enabled**) belongs to the daemon: change it in one TUI and every other open TUI shows it at once. |

**Your microphone is only open while something is recording.** The instance
reports when a recorder attaches to its virtual microphone, and only then does
fleet start capturing; it stops the moment the recorder detaches. While it is
open the TUI header shows `● MIC` and the Settings status row names the
instances listening. The daemon also logs every change in who is recording, and
from which client, to its `~/.fleet/fleet.log` (`mic live` / `mic idle`) — on
the daemon's machine, which with a remote fleet is not the machine whose
microphone opens.

**Any client of the daemon can choose any connected client's microphone.** The
selection is a daemon setting, so someone at another machine can make *your*
microphone the source — which is the point when both machines are yours. Your
TUI still shows `● MIC` the moment it opens, and it only ever opens for a
recorder running in an instance. Only connect a machine to a daemon whose other
users you would hand a microphone to; turning **Enabled** off, or closing the
TUI, takes the machine out of the list.

How it fits together:

- **On your machine** the TUI (or `fleet mic attach`, for running without one)
  records with whatever is installed — `parec` (PulseAudio / PipeWire / WSLg),
  `arecord`, `ffmpeg`, or SoX `rec`; on macOS `ffmpeg` (`brew install ffmpeg`) —
  and streams 16 kHz mono PCM to the daemon. Each one announces its machine's
  name (the hostname; `FLEET_MIC_CLIENT` overrides it) and capture devices,
  which is what the **Source** selector on every other client lists. With
  several attached, exactly one supplies the audio: the selected client, else
  the most recently opened. The others keep their microphones closed.
- **The daemon** relays it to the instances that are recording.
- **In the instance** a small private PulseAudio server exposes the stream as
  the default source, and `/etc/asound.conf` makes it the ALSA default too — so
  `arecord`, SoX, ffmpeg and native ALSA/Pulse clients all find a microphone with
  no configuration. Fleet installs `pulseaudio`, `pulseaudio-utils`, the ALSA
  pulse plugin and `alsa-utils` for this (apt, apk and dnf images; needs root or
  passwordless sudo, like fleet's other installs; log at
  `~/.fleet/startup/mic.log` inside the instance). An existing
  `/etc/asound.conf` that fleet did not write is left alone — and if that leaves
  the ALSA default not reaching PulseAudio (so `arecord` would record silence),
  the instance gets a warning saying so instead of a microphone that silently
  does nothing.

An instance's virtual microphone reports in every 5 seconds; when the path to
it dies, fleet closes your microphone within 15 seconds.

Devcontainer and Kubernetes instances; Codespaces and Coder workspaces are
skipped. On a cluster that runs no root, see [Audio](doc/kubernetes.md#10-audio).

## Audio output

Audio output defaults to **on**, with **Auto** selected, so you can hear audio
from your devcontainer instances. Configure it under **Settings → Audio Output**.
Existing saved off settings are preserved. If you used an earlier beta and
changed any setting, output may have been saved as off even if you never changed
the output toggle. Turn it on under **Settings → Audio Output** to enable it.
When connected to a daemon that predates audio output, output defaults to off;
upgrade that daemon to use playback.

The **Output device** row cycles through **Auto**, each connected client's system
default, and its speakers or headphones. Devices always belong to a client: a
local fleetd and a fleetd reached through SSH or a gateway use the same path.
Keep a TUI or `fleet output attach` running on the computer that should play.

**Auto** uses the most recently connected playback client and its system default.
If a pinned client disconnects, the newest remaining client uses its own default
until the pinned client returns. A missing device falls back to that client's
system default. Selection changes take effect during playback and are pushed to
all connected TUIs. Microphone and output can be enabled independently.

Linux clients use `paplay` (PulseAudio/PipeWire/WSLg, from `pulseaudio-utils`) or
`aplay` (`alsa-utils`). macOS clients use SoX (`brew install sox`). The selector
shows playback devices announced by those clients. Client names follow the
microphone's naming convention, including `FLEET_MIC_CLIENT` for duplicate
hostnames. A client inside an instance does not offer fleet's own virtual sink.

Instances get a virtual **FleetAudioOutput** sink as their PulseAudio default.
With output enabled, Fleet installs `pulseaudio`, `pulseaudio-utils`, the ALSA
pulse plugin and `alsa-utils` using apt, apk or dnf; this requires root or
passwordless sudo inside the instance. New devcontainers receive this setup at
creation, including fleets run without an attached playback client. Existing
running instances receive it when a playback client attaches. After upgrading
from a version without output settings, this can install audio packages in all
running devcontainers. The TUI automatically attaches as a playback client when
output is enabled. To opt out before upgrading, set `"enabled": false` in the
`"output_settings"` object in the daemon host's `~/.fleet/config.json` before
starting the upgraded daemon or TUI. If that object is absent, add
`"output_settings": {"enabled": false}` while preserving the other settings.
Setup failures appear as instance warnings.

Fleet also installs the ALSA configuration used by the microphone. Existing
custom ALSA defaults are preserved; a warning explains when they may bypass
Fleet's output. Audio uses 48 kHz stereo PCM, with bounded queues and mixing on
the receiving client so multiple instances can play together. Silence is not
sent: an instance's output streams only while it plays sound (and a few frames
after), and each client buffers 80 ms per stream to absorb jitter. Devcontainer
and Kubernetes instances are supported; Coder and Codespaces workspaces are
skipped, as for the microphone.

**Voice calls under load.** Some Debian and Ubuntu versions of
`libasound2-plugins` treat a short gap in playback timing data as a fatal error.
This can end a Codex voice call. When Fleet manages the ALSA default and
recognizes an affected package, audio setup tries to build the
[corrected PulseAudio plugin](https://github.com/alsa-project/alsa-plugins/commit/811c2ce69d1265ace42a05ef045ca1b4ed72e01c).
It uses the image's `cc` and `curl`, verifies the upstream source against pinned
SHA-256 hashes, and downloads missing headers with apt into a temporary directory.
Fleet caches the plugin under `/usr/local/lib/fleet` and leaves package files
intact. If the build fails or setup runs without root, the packaged plugin
remains available. Check `~/.fleet/startup/output.log` or
`~/.fleet/startup/mic.log` for the result. Rebuild an already provisioned
devcontainer to pick up the fix.

```bash
fleet output devices  # this client's playback devices
fleet output targets  # connected clients and outputs; * marks the selected one
fleet output attach   # offer playback without keeping a TUI open
```

## Themes

The TUI ships with eight color themes — four dark, four light — chosen under
**Settings → General → Theme** (`←`/`→` or `enter` cycles; the row previews each
theme's key colors). The default, **Fleet**, is the original look.

| Dark | Light |
|------|-------|
| Fleet (default) | Gruvbox Light |
| Gruvbox Dark | Catppuccin Latte |
| Catppuccin Mocha | Tokyo Night Day |
| Tokyo Night | Solarized Light |

A theme recolors everything fleet itself draws — the TUI, the instance color
tags, the banner — and, inside tmux, the pane dividers of fleet's window (the
previous divider styles are put back when fleet exits; Fleet leaves them
alone). It does **not** recolor what runs *inside* the panes: a shell or an
agent draws with your terminal emulator's palette, so set the emulator to the
matching scheme and fleet's accents will agree with it. Fleet never paints a
page background either, so a light theme is a set of accents that read on a
light terminal, not a light page.

The theme is a preference of the machine you sit at, not of a fleet: it is
stored on your local daemon (like the [armada](#fleet-armada-multiple-remote-fleets)
registry) and stays put when you switch the TUI onto a remote fleet. Hex
colors need a truecolor terminal; inside tmux that means tmux must advertise
it (e.g. `set -as terminal-features ",*:RGB"`), otherwise the shades round to
the nearest of the 256 ANSI colors.

## Claude Code status mod

Every devcontainer instance's Claude Code gets a fleet mod that draws a band
above the prompt:

```
fleet-man/feature-auth  ⚑ api/bugfix-42 stopped     ● 3 working  ○ 2 idle  Admiral connected
```

- **`fleet/instance`** — the instance this Claude Code runs in, so you don't
  type into the wrong one.
- **`⚑ … stopped`** — another instance's agent just went from working to idle;
  shown for about 15 seconds.
- **`● working` / `○ idle`** (right-aligned) — the agents across *every* fleet
  on the daemon, not just this instance (idle is the TUI's `⏸`).
- **`Admiral connected`** — a fleet MCP server is among this session's tools
  ([Fleet MCP inside instances](#fleet-mcp-inside-instances)). Turning a
  fleet's Fleet MCP off keeps it from new sessions; a session already running
  keeps its fleet MCP connection, and the indicator, until it restarts.

On by default; **Settings → Agent Status Lines → Fleet status mod** turns it off, and
running sessions follow within seconds. The counts are live while a fleet TUI
is connected (the daemon only polls agents then); without one the band shows
just the name. The band shortens to fit narrow terminals, the name last. The
band above the prompt is one slot: when fleet's mod hooks first, a band your
own mod draws there is kept, stacked above fleet's; a mod hooked before
fleet's that draws its own band without handing on hides fleet's.

`~/.fleet/fleet.rc` runs `fleet claude-mod-env`, which writes the mod (it ships
inside the fleet binary) under `~/.cache/fleet/claude-mod` and adds it to
`CLAUDE_CODE_PLUGIN_DIRS`; nothing is written to `~/.claude`. The daemon feeds
it `/fleet-mounts/control/claude-status.json`. Devcontainer and Kubernetes
instances.

## Your SSH agent on a remote fleet

A remote host has its own SSH keys, not yours, so by default a remote fleet
cannot `git clone` your private repos over ssh. Turn on **`[ agent: on ]`** on the
remote's row in **Settings → Fleet Armada** (right arrow to reach it, enter to
toggle) and fleet forwards your local ssh-agent to that fleet while you are
connected to it, like `ssh -A`: the remote daemon's own clones and every process
in its devcontainer instances use your keys. A newly added `ssh://` remote starts
with it on only when your ssh config says `ForwardAgent yes` (or
`$SSH_AUTH_SOCK`) for that host. The row shows whether your agent is in use.

The TUI streams agent requests over the fleet connection itself, so it works for
SSH and gateway remotes alike and needs nothing from the remote's `sshd`.
`fleet up`, `clone`, `rebuild`, `fleet shell` and a VS Code connection
(`fleet ssh-proxy`) against that remote carry your agent the same way for their
duration; they step aside for a
TUI that is also providing, rather than taking over from it. On the remote, the
daemon listens on a relay socket in each instance's control directory
(`/fleet-mounts/control/ssh-agent.sock` inside the instance) and points its own
`SSH_AUTH_SOCK` at a host relay socket. Instances get `SSH_AUTH_SOCK`, and the
daemon redirects its own, only once something can answer there: the daemon was
started with an agent of its own, or a client has forwarded one to it before
(and **Remote Fleet** is on). Each connection goes to the newest connected
client that can serve it, else to the host's own agent, chosen afresh every
time: reconnecting or switching machines takes effect at once, with no rebuild,
and so does restarting your agent at the same socket path (if it moves, restart
the TUI). A client that stops answering — a laptop gone to sleep — is skipped
within half a minute. An instance's socket serves any process in that
instance's container (or a container nested in it), whatever its uid; other
users on the host are refused.

The trade-off is the one `ssh -A` has: while you are connected, anything on that
host that reaches the relay — root, its fleet user, every process in its
instances, automation that fires meanwhile — can use your agent. It can list
your keys and ask for signatures, nothing else: fleet refuses every other
request before it reaches your agent, so the remote cannot add or remove keys,
lock the agent, or load PKCS#11/security-key providers. Every relayed
connection is also bound as forwarded, the way `ssh -A` binds it, so your agent
applies its own rules for remote clients, and keys you added with destination
constraints (`ssh-add -h`) are not offered through fleet at all. The same rules
hold for instances on your own machine reaching the agent the daemon was
started with. The keys never leave your machine; use `ssh-add -c` to confirm
each use. With nobody connected, automation cannot use your agent: give the
host its own deploy key for unattended work. The host's owner can refuse
forwarding with `FLEET_SSH_AGENT_SOCK=off`. On a macOS host, instances keep
Docker Desktop's agent (a host socket cannot cross into its VM); the host-side
clone still uses yours. Kubernetes instances reach the agent through the same
relay socket from any daemon host, macOS included; see
[Networking](doc/kubernetes.md#8-networking) for how `FLEET_SSH_AGENT_SOCK`
applies to them.

When a daemon clone encounters an unknown git server's SSH host key, the
connected TUI shows its key type, SHA256 fingerprint, and the `known_hosts`
file on the **fleet host**. Verify the fingerprint with the git server's
administrator, then press **a** to save that key and retry the clone, or
**r** / **Esc** to reject it. `fleet up` on a terminal asks for the same
decision (type `accept`); piped input cannot approve a key. This also works
when adding a fleet and inspecting its repository, over SSH or a gateway.

Only the displayed, accepted key is saved. Changed or revoked keys remain a
hard failure. Rejecting, disconnecting, or running with nobody connected
leaves the clone failed with a command to trust the host manually. Custom
`GIT_SSH_COMMAND`, `GIT_SSH`, and `core.sshCommand` settings are preserved;
those transports, and SSH proxy/jump hosts that `ssh-keyscan` cannot follow,
use the manual-trust hint instead of an automatic prompt.

## Environment Variables

Variables fleet **reads** (set them to configure behavior):

| Variable | Values / format | What it does |
|----------|-----------------|--------------|
| `FLEET_GATEWAY` | `https://gw:50051/<id>` (or `http://…` for a cert-less/h2c gateway) | Drive a *remote* daemon through a fleet gateway (full gRPC control). Takes precedence over `FLEET_SERVER` and the local socket. See [Remote MCP](#remote-mcp). |
| `FLEET_TOKEN` | bearer token | Token for `FLEET_GATEWAY`. Defaults to `~/.fleet/mcp.token` on the daemon's own host. |
| `FLEET_SSH` | `ssh://[user@]host[:port]` | Drive a remote daemon over an SSH tunnel your local daemon maintains (no gateway, no token). See [Remote control over SSH](#remote-control-over-ssh). |
| `FLEET_SERVER` | `host:port` | Drive a remote daemon over plain TCP (no gateway). |
| `FLEET_DEVCONTAINER_BUILDKIT` | `auto` (default), `never` | BuildKit mode for Fleet-managed devcontainers. See [Devcontainer BuildKit](#devcontainer-buildkit). |
| `FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID` | `default`, `never`, `on`, `off` | Remote-user UID/GID rewrite mode. See [Devcontainer UID Rewrite](#devcontainer-uid-rewrite). |
| `FLEET_SSH_AGENT_SOCK` | absolute path, `off`, or `none` (case-insensitive) | How instances reach the SSH agent. By default they use the daemon's relay socket on Linux (see [Your SSH agent on a remote fleet](#your-ssh-agent-on-a-remote-fleet)) and Docker Desktop's VM-side `/run/host-services/ssh-auth.sock` on macOS (OrbStack and `colima --ssh-agent` are path-compatible). A path bind-mounts that socket instead — set it if your Docker backend exposes the agent elsewhere (default Colima, Podman machine, Rancher Desktop); instances then bypass the relay, so an agent forwarded by an Armada client reaches only the daemon's own git. `off`/`none` disables agent forwarding entirely, the relay and forwarding from Armada clients included. Kubernetes pods always use the relay socket: a path that is a live socket on the daemon host is what it serves them, a missing one falls back to the relay (with a `fleet.log` warning), and `off` leaves pods without an agent. |
| `FLEET_KUBE_*_TIMEOUT` | Go duration or seconds | How long fleetd waits on a cluster before a create or start gives up (disk bind, scheduling, image pull, seed, pod start, agent, shared state, lifecycle hooks, clone snapshot and copy). Defaults and names in [Fleet on Kubernetes](doc/kubernetes.md#15-environment-variables). |
| `FLEET_OPENER` | program (+ args, whitespace-split) | Program `fleet open` / in-instance `fo` hands a copied file to instead of the desktop opener (`xdg-open`, `open`, `wslview`), e.g. `imv -f`. Read by whichever process opens the file: the CLI for `fleet open`, the TUI for `fo`. Executables are never opened. |
| `FLEET_MIC_CAPTURE` | shell command | Replace fleet's microphone recorder: the command's stdout must be raw 16 kHz mono signed 16-bit little-endian PCM. For audio stacks fleet can't drive itself (e.g. `sox -t coreaudio "My Mic" -t raw -r 16000 -e signed -b 16 -c 1 -`). Read by the process providing the microphone (the TUI / `fleet mic attach`). Fleet cannot pass your command a device, so the Device setting reaches it as `FLEET_MIC_DEVICE` (the raw configured id, empty for the system default) for it to honour or ignore. See [Microphone](#microphone). |
| `FLEET_MIC_CLIENT` | name | The name this machine's microphone provider announces to the daemon — what its devices are listed under in **Settings → Microphone → Source** and what the selection is stored against. Defaults to the short hostname; set it to tell apart two machines that share one. Read by the process providing the microphone (the TUI / `fleet mic attach`). See [Microphone](#microphone). |
| `CODER_URL` | URL | Coder deployment URL (Coder backend). |
| `CODER_SESSION_TOKEN` | token | Coder API token (Coder backend). |
| `CODER_CONFIG_DIR` | path | Override the Coder CLI config dir. |

Variables fleet **exports** for MCP clients (written to `~/.fleet/mcp.env`, sourced from `~/.bashrc`):

| Variable | What it does |
|----------|--------------|
| `FLEET_MCP_URL` | The loopback MCP endpoint, `http://127.0.0.1:<port>`. |
| `FLEET_MCP_TOKEN` | The MCP bearer token. |
| `FLEET_MCP_PORT` | The MCP server's port. |

Fleet also **respects** standard environment when present: `HOME` (the `~/.fleet`
location), `TMUX` (enables split-pane mode when run inside tmux), `SSH_AUTH_SOCK`
(the daemon's agent, relayed into instances for SSH/git; a client's, forwarded to
remote fleets with `[ agent: on ]`), and `WSL_DISTRO_NAME` / `WSL_INTEROP`
/ `WAYLAND_DISPLAY` (platform detection for clipboard and browser integration).

## Requirements

- Linux (including Ubuntu on WSL2) or macOS
- Docker
- [devcontainer CLI](https://github.com/devcontainers/cli) (`npm install -g @devcontainers/cli`, Node.js 22.12 or later)
- tmux
- Optional: `gh`, the Coder CLI, a clipboard tool (wl-clipboard or xclip) for the TUI
- Optional: a Kubernetes cluster and a kubeconfig for it on the daemon host
  ([Kubernetes](#kubernetes))

On first launch, `fleet` lists the tools the GUI uses (all but the clipboard
tool) and updates the list as you install them. On Debian,
Ubuntu, Fedora, Arch and openSUSE (and RHEL, for tmux and the devcontainer CLI)
its **Install** button installs a tool with the system's package manager, asking
for your password. On a Mac with Apple Silicon it installs with
[Homebrew](https://brew.sh), and Homebrew itself first when it's missing; Docker
is Docker Desktop there, and one that's installed but not running gets a **Start**
button. Elsewhere **Install** opens the tool's install page. **AI Install**
opens a terminal where Claude Code installs it with you.

## Development

Building from source, tests, and the protobuf workflow: see [DEVELOPMENT.md](DEVELOPMENT.md).

## Windows WSL Setup

Fleet is a Linux CLI, but it can run on Windows through WSL2. The confirmed
setup is:

- Ubuntu on WSL2
- Docker Desktop with WSL integration enabled for the Ubuntu distro
- Node installed with `nvm`
- `@devcontainers/cli` installed under the nvm-managed Node
- Fleet installed somewhere on the WSL `PATH`, such as `~/.local/bin/fleet`

Inside WSL:

```bash
nvm install 22
nvm alias default 22
nvm use default
npm install -g @devcontainers/cli
```

On Docker Desktop plus WSL, if devcontainer startup fails while building the
UID-adjustment or feature image, disable BuildKit for Fleet-managed
devcontainers. If the failure is specifically in `updateUID.Dockerfile`,
disable the devcontainer CLI's remote user UID rewrite as well:

```bash
export FLEET_DEVCONTAINER_BUILDKIT=never
export FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID=never
```

To persist that setting:

```bash
echo 'export FLEET_DEVCONTAINER_BUILDKIT=never' >> ~/.bashrc
echo 'export FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID=never' >> ~/.bashrc
```

See [Windows WSL notes](docs/windows-wsl-notes.md) for a full health check and
disposable smoke-test workflow.

Every devcontainer shares the WSL VM's memory, and a devcontainer.json rarely
sets a limit. One runaway process in one instance (a test, a build, an agent's
command) can then fill the VM, which stops responding and pages its disk until
it is restarted. Give each fleet a **Memory limit** (Edit fleet → Instances,
or `instance_memory_limit_gb` over MCP), in GB: a process past it is killed
inside its own instance. It caps devcontainer instances, swap included, and
Kubernetes instances, where it is the pod's memory limit ahead of the
cluster's `memory_limit`. It applies when an instance is created or rebuilt,
and a repo whose `runArgs` set their own `--memory` keep theirs.

## Devcontainer Customizations

Fleet reads project-level settings from a `customizations.fleet` block in a
repo's `devcontainer.json`. This follows the standard devcontainer pattern
where each tool owns a namespaced sub-object under `customizations` (VS Code
uses `vscode`, GitHub uses `codespaces`, and so on) — Fleet reads `fleet` and
ignores the rest.

```jsonc
{
  "image": "mcr.microsoft.com/devcontainers/base:ubuntu",
  "customizations": {
    "fleet": {
      "browser": {
        "initialUrl": "http://localhost:3000"
      },
      "fleetLaunch": {
        "sites": [
          {
            "title": "API",
            "subTitle": "REST backend",
            "url": "http://localhost:3000",
            "healthCheck": "http://localhost:3000/healthz"
          }
        ],
        "apps": [
          {
            "title": "Logs",
            "command": "docker run -d -p 16768:8080 -v /var/run/docker.sock:/var/run/docker.sock amir20/dozzle:latest",
            "port": 16768
          }
        ]
      }
    }
  }
}
```

### `browser.initialUrl`

The address the built-in browser (`b` in the TUI) opens to instead of
`about:blank`. Handy for jumping straight to a dev server or app running
inside the instance.

### `fleetLaunch.sites`

A directory of links to the dev services running inside the instance. Each
entry has:

- `title` — the primary label for the link.
- `subTitle` — secondary descriptive text shown under the title (optional).
- `url` — the address the link navigates to.
- `icon` — an image shown before the title, used verbatim as an `<img>`
  source so any path the browser can load works, e.g. an `https` URL or a
  `data:` URI (optional).
- `healthCheck` — an address polled to indicate whether the service is
  reachable; a healthy service shows a green heart, an unreachable one a red
  skull, and hovering reveals the HTTP status (optional).

### `fleetLaunch.apps`

Embedded apps shown as extra tabs on the Fleet Launch page, alongside the
Links tab. Each app gets its own tab; opening it starts the app inside the
instance and embeds it in an iframe. This is how you surface a web UI that
lives in the instance — a log viewer, a database console, a build
dashboard — without leaving Fleet Launch. Each entry has:

- `title` — the label shown on the app's tab.
- `command` — a bash command that starts the app. It runs the first time
  the tab is opened, unless the app's `port` is already answering (so a
  second open or a browser relaunch won't double-start it). The command is
  started in the background, so it can be a blocking server or a
  self-detaching one like `docker run -d`. Optional — omit it for an app
  that is already running and only needs to be embedded.
- `port` — the localhost port the app serves on. Once it answers, the tab
  iframes `http://localhost:<port>`; if it never comes up, the tab shows an
  error instead.

The app is shown in an iframe, so it must allow being framed. An app that
sends `X-Frame-Options: deny`/`sameorigin` or a restrictive
`Content-Security-Policy: frame-ancestors` will render as a blank "refused
to connect" box; configure it to permit embedding. For example, Grafana
needs `GF_SECURITY_ALLOW_EMBEDDING=true`.

For example, to replace Fleet's former built-in Dozzle log viewer:

```jsonc
"apps": [
  {
    "title": "Logs",
    "command": "docker run -d -p 16768:8080 -v /var/run/docker.sock:/var/run/docker.sock amir20/dozzle:latest",
    "port": 16768
  }
]
```

### Precedence: `initialUrl` vs. Fleet Launch

When a devcontainer.json sets **both** `initialUrl` and a Fleet Launch
block (any `fleetLaunch.sites` or `fleetLaunch.apps`), the per-fleet
**Prefer Fleet Launch** setting decides which the browser opens to:

- off — `initialUrl` wins.
- on — the Fleet Launch page wins.

The **first** time you open the browser on a fleet whose workspace has both
configured, the TUI prompts you to choose, and saves your answer as the
fleet's Prefer Fleet Launch setting. You can change it later by editing the
fleet (`e` in the TUI). When only one of the two is configured, that one is
used and the setting has no effect.

## Fleet Launch (in-instance TUI)

`fleet launch` is a small terminal UI you run **inside an instance** (over
`fleet exec`, in a `fleet code` terminal, or any shell in the container). It
reads the workspace's `customizations.fleet.fleetLaunch` block — the same
`sites` and `apps` described above — and lays them out as a navigable grid of
squares: a "Links" section for `fleetLaunch.sites` and an "Apps" section for
`fleetLaunch.apps`.

```bash
# auto-detect .devcontainer/devcontainer.json (or ./devcontainer.json) in cwd
fleet launch

# or point it at an explicit devcontainer.json
fleet launch --config ./path/to/devcontainer.json

# print the configured links and apps (and the names you can launch), then exit
fleet launch list

# open a link or app directly by name (a unique prefix is enough), as if clicked
fleet launch graf
```

In the grid, navigate with the arrow keys or `hjkl`, or click a square with the
mouse; `enter` or a click activates the selected square, and `q`/`esc`/`ctrl+c`
quits. Activating a **link** opens the host browser to its `url`; activating
an **app** first starts the app's `command` on its `port` inside the instance
(only if the port isn't already answering), waits for it to come up, then
opens the host browser to `http://localhost:<port>`.

`fleet launch list` prints the configured Links and Apps with their targets and
exits — handy for discovering the names. `fleet launch <name>` performs that
same link/app activation headlessly, without opening the grid. The name is
matched case-insensitively against the titles: an exact title wins, otherwise a
unique prefix is enough (so `fleet launch graf` opens "Grafana"). If a prefix
matches more than one, the candidates are listed so you can type more.

The browser lives on the **host** (it is proxied into the container by
fleet's own browser proxy, `fleet browser-proxy`), so the in-instance TUI can't
open it directly. Instead it drives the
host browser over a **control socket** — a unix domain socket the host `fleet`
TUI creates per instance and bind-mounts into the instance (the same mechanism
as mounting `docker.sock`). The running host `fleet` TUI listens on that socket
and opens or navigates the browser when `fleet launch` sends it a request. If
the host `fleet` TUI isn't running, `fleet launch` still renders the grid so
you can browse the configured options, but shows a status line noting that
opening won't work until a host connection exists.

Only instances **created or cloned after** this feature was added get the
control-socket mount; pre-existing instances need to be recreated for
in-instance launch to drive the host browser.

## Devcontainer BuildKit

Fleet uses the devcontainer CLI's default BuildKit behavior unless explicitly
configured. If Docker Desktop on WSL fails while building the devcontainer
UID-adjustment image, disable BuildKit for Fleet-managed devcontainers:

```bash
export FLEET_DEVCONTAINER_BUILDKIT=never
```

Accepted values are `auto` and `never`.

## Devcontainer UID Rewrite

Fleet uses the devcontainer CLI's default remote-user UID/GID rewrite behavior
unless explicitly configured. On Docker Desktop plus WSL, that rewrite can fail
while building `updateUID.Dockerfile`. To disable it for Fleet-managed
devcontainers:

```bash
export FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID=never
```

Accepted values are `default`, `never`, `on`, and `off`.

### A daemon running as root

The rewrite gives the container's user the UID of whoever runs the daemon, so
that user can write the checkout bind-mounted into its container. It cannot do
that for a daemon running as root on Linux: UID 0 already belongs to the
image's root, and a non-root `remoteUser` keeps its own UID. Fleet closes the
gap from the other side there. It starts the container with the lifecycle
commands held back, changes the owner of the instance's checkout to the
`remoteUser`'s UID and GID, and then runs the lifecycle commands
(`onCreateCommand` through `postAttachCommand`), so the first of them can
already write the workspace. The provisioning log names the handover:

```
fleet: handing the workspace to the container's user node (1000:1000)
```

A container whose user is root needs none and gets none. The daemon still reads
the checkout's branch afterwards, by naming that one directory to git as safe
for that one command. This assumes Docker's default of not remapping user
namespaces.
