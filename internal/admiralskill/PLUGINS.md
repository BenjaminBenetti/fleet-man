# GUI plugins: panes of the user's own

The fleet desktop GUI (`fleet gui`) loads panes that the user writes, or has an
agent write. A pane is a React component in a folder of `~/.fleet/plugins`. It
runs inside the GUI's own window: same React, same components, same theme, same
stores. It can do all that the GUI can.

Nothing is installed or compiled by hand. A running GUI watches the folder,
bundles what changed and swaps it in about half a second after a save. Its own
bundler reads TypeScript and JSX, so there is no package.json, dev server or
build step.

This guide is also `~/.fleet/plugins/.sdk/GUIDE.md`, beside what it refers to:

| Path under `~/.fleet/plugins/.sdk` | |
| --- | --- |
| `src/` | The GUI's source, of the very version that runs. `src/plugin/api.tsx` is the module `"fleet"`. |
| `src/api/proto.gen.ts` | TypeScript types of every daemon RPC and message. |
| `proto/` | The daemon's gRPC contract with its comments. |
| `exports.json` | Every module a plugin can import and the names it exports. |
| `VERSION` | The fleet version it is of. |

The folder is made by `fleet gui` and by every `fleet gui plugin` command. Fleet
rewrites it when it is upgraded: read it, never edit it. The same source is at
<https://github.com/BenjaminBenetti/fleet-man> (`gui/src`, `fleetgrpc/*.proto`).

The protobuf spec also comes from the MCP tool `fleet_proto_spec`: the whole
contract without arguments (about 45k tokens), or with `name` one RPC or message
and every type it uses (`{"name": "GetState"}`).

## Where things are

```
~/.fleet/plugins/
  my-pane/            a plugin; the folder's name is its id (a-z, 0-9, dashes)
    plugin.json       what it is
    index.tsx         what it does
    …                 any other source, styles and pictures it imports
  .sdk/               what this guide refers to
  .status/my-pane.json   the last build, what the window made of it, what it threw
  .data/my-pane.json     what it keeps (useStored)
  .trash/             deleted and replaced plugins
~/.fleet/gui/registries/   plugin registries, and where installed ones came from
```

Plugins are on the machine the GUI runs on, whichever daemon it is connected to.
A folder may be a link to one elsewhere, such as a git checkout. Names that
start with a dot are not plugins. Save a new plugin's files before its
`plugin.json`, or all at once: a folder counts from the moment it has one.

*Settings → Plugins* exports plugins to a zip file and imports them from one, which
may also be GitHub's of a repository. An export has the whole folder: of
`node_modules` the packages the plugin is built from, and no names that start with
a dot. What it keeps (`.data`) is not in it: a token belongs there, in `useStored`,
not in the source. Files that are imported from outside of the folder, or from a
hidden one, cannot be exported. The name, `version`, `author` and `description` of
`plugin.json` are what others see before they import it.

`fleet gui plugin` is the command line for them:

```
fleet gui plugin list
fleet gui plugin new <id> [--name NAME]     # a small pane that works, to start from
fleet gui plugin check [id...] [--types]    # build; with the GUI running, also whether it loaded and what it threw
fleet gui plugin open <id> [pane] [--fleet F] [--instance I]    # open a pane in the running GUI
fleet gui plugin shot <id> [pane] [--fleet F] [--instance I]    # the same, and print the path of a PNG of it
```

`check` exits 0 only when all is well, and reports errors by file and line of the
source. `--types` runs the TypeScript compiler, which the build does not (it only
strips types); the first time it installs it with npm. The user sees every save
live, so a pane that is being worked on is open in front of them.

`shot` is how to see a pane. The picture is of the panel as it is, in the theme in
use; `--theme light`, `--theme dark` (or a theme's id), `--width` and `--height` (up to the
panel's own) show it otherwise while it is taken. For a state that is not there,
such as a merged pull request, render made-up data until it looks right.

## Plugin registries

A registry is any Git repository, of any name and on any host, that offers
plugins to install. It says so with a `.fleet/registry.json` at its top, and has
each plugin in a folder of `.fleet/plugins`, just as it would be in
`~/.fleet/plugins`. The rest of the repository is whatever it is: a team's plugins
can live beside their product's code.

```
.fleet/
  registry.json         {"formatVersion": 1, "name": "Team Fleet Plugins", "description": "…"}
  plugins/
    branches/           a plugin; the folder's name is its id
      plugin.json       name, version and api are required here
      index.tsx
      …
README.md, src/, …      anything else; fleet does not look at it
```

- `formatVersion` is 1; a registry of another is refused. `name` is what users
  see, not what identifies it: that is its Git address and branch.
- Only folders directly in `.fleet/plugins` are plugins. A registry's
  `plugin.json` must have `name`, a [SemVer](https://semver.org) `version` such as
  `1.4.0` or `2.0.0-beta.1`, and `api`. One with an `api` newer than the GUI's is
  listed as needing a newer Fleet; one that is broken is listed with why, and
  neither can be installed.
- A plugin is installed as it is in its folder: files only, no names that start
  with a dot, no links and no submodules (a plugin with one cannot be installed),
  64 MB and 20,000 files at most. Nothing is fetched for it and no script runs:
  ship what it needs, `node_modules` packages included, in its folder. Its
  `plugin.json` is 64 KB at most, with a name of 100 characters, a description
  of 1,000 and 32 panes at most.
- Fleet fetches only the branch's last commit, but all of that commit: in a large
  repository, a registry is as slow to fetch as its files are many.

Fleet's own repository is a registry, *Fleet*:
`https://github.com/BenjaminBenetti/fleet-man.git`, with its plugins in
[`.fleet/plugins`](https://github.com/BenjaminBenetti/fleet-man/tree/main/.fleet/plugins).

To publish, merge into the branch the registry follows, its default branch unless
a user chose another; no tag, zip or index is needed. Raise the plugin's own
`version` with every change to its folder: a change under the same version is not
offered as an update, nor is a lower version. A commit that changes nothing in a
plugin's folder is no update of it. To try one before it is merged, copy its
folder into `~/.fleet/plugins` or check it with `fleet gui plugin check`.

*Settings → Plugin Registries* adds a registry by its address: `https://…`,
`ssh://…`, `git@host:path` or, of one on this machine, `file:///path`. Fleet uses
the machine's own `git`, so a private one signs in with the user's SSH key or
credential helper; an address with a token or password in it is refused. It
fetches the branch's last commit into `~/.fleet/gui/registries` and reads it there
without checking it out, so nothing of the repository runs. A registry lists its
plugins with their version, API and whether they are installed from it; Install
installs exactly the commit that was shown; a search box filters them by name,
id, description or author. The first install from a registry asks to trust it: a
plugin runs with all the rights of the GUI, and there is no sandbox.

What came from a registry says so in *Settings → Plugins*, with a link to it;
the rest are local plugins, which fleet never updates. While the GUI runs it looks
for updates every four hours and whenever that page opens: one fetch of each
registry a plugin came from, and a registry that cannot be reached is shown as
such, not as up to date. An update is one click, *Update to …* on the plugin's
row, and only ever of the plugin's own registry: never of another with a plugin
of the same id, nor of one that was removed or added again with another address.
One the user changed (a file's content, or on macOS and Linux whether it runs),
added a file to (a hidden one too), or put a link or special file in, is not
replaced. Its row offers *Discard local changes* instead, after asking, even with
its `plugin.json` gone: that puts back exactly the version that was installed,
from fleet's copy of its registry (never a newer one), and moves the changed
folder to `.trash`; then it can be updated. A folder with a link or special file
in it is never discarded: fix it by hand. An update or a discard keeps what the plugin keeps (`.data`) and moves
the folder it replaces to `.trash`. To go back to a version before, delete the plugin and move its
folder from `.trash` back to `~/.fleet/plugins/<id>`: it is a local plugin then.
Removing a registry leaves its plugins installed, without updates. Deleting a
plugin, or importing one of the same id from a zip file, makes fleet forget where
it came from.

## plugin.json

```json
{
  "name": "Branches",
  "description": "What every instance has checked out",
  "version": "0.1.0",
  "author": "…",
  "icon": "git-branch",
  "api": 1,
  "main": "index.tsx",
  "panes": [
    { "id": "main", "title": "Branches", "of": "app", "place": "main" },
    { "id": "log", "title": "Git log", "icon": "history", "of": "instance", "place": "right", "width": 340, "export": "Log" }
  ]
}
```

Everything is optional. Without `panes` there is one, `main`, which is `main`'s
default export. `icon` is a [Lucide](https://lucide.dev/icons) name. A pane has:

| | |
| --- | --- |
| `id` | Its name within the plugin. |
| `title`, `description`, `icon` | What menus and its tab show; the icon is the plugin's unless given. |
| `of` | What there is one of it for. `app` (usual): one pane, in the `+` menu of tab bars and the command palette. `fleet` or `instance`: one for each, in the fleet's or instance's context menu and the palette; its component gets `fleet` and `instance` as props. |
| `place` | Where it opens: `main` (usual), `left`, `right` or `below`. The user can drag it anywhere. `width` and `height` are its size beside the main area. |
| `export` | The name of the export that is its component, `default` unless given. |
| `keep` | Keep it mounted while another tab covers it. Without it a covered pane is unmounted and starts anew. |

`"submenu": true`, beside `panes`, lists a plugin's panes in a submenu with the
plugin's name and icon, in the `+` menu of tab bars, the Layouts menu and the
context menus of fleets and instances. It suits a plugin with several panes. A
menu that only one of them belongs in lists that one directly. The command
palette finds each pane by its title; those of fleets and instances have the
plugin's name before it there. A fleet from before it warns of the unknown field
and lists the panes one by one.

An `app` pane that follows the active instance suits most things better than an
`instance` pane: one pane that shows whatever the user is at. An `instance` pane
suits several side by side.

## A pane

```tsx
import { Badge, Empty, branchOf, displayName, openInstance, refKey, setActive, useActiveInstance, useData, useFleets, type PaneProps } from "fleet";
import "./style.css";

export default function Branches(_: PaneProps) {
  const fleets = useFleets();
  const active = useActiveInstance();
  const runtime = useData((s) => s.runtime);
  const rows = fleets.flatMap((f) => f.instances.map((i) => ({ ref: { fleet: f.name, instance: i.name }, i })));
  if (!rows.length) return <Empty title="No instances yet" />;
  return (
    <div className="branches">
      {rows.map(({ ref, i }) => {
        const on = !!active && refKey(active) === refKey(ref);
        return (
          <div key={refKey(ref)} className={on ? "row is-on" : "row"} onClick={() => setActive(ref)} onDoubleClick={() => openInstance(ref)}>
            <span className="grow truncate">{displayName(i)}</span>
            <Badge tone={on ? "accent" : "neutral"}>{branchOf(i, runtime[refKey(ref)]) || "?"}</Badge>
          </div>
        );
      })}
    </div>
  );
}
```

```css
.branches { height: 100%; overflow: auto; padding: 12px; display: flex; flex-direction: column; gap: 4px; }
.branches .row { padding: 6px 10px; border-radius: var(--r-sm); cursor: pointer; }
.branches .row:hover { background: var(--hover-soft); }
.branches .row.is-on { background: var(--accent-soft); color: var(--accent-text); }
```

The pane's element fills the panel and scrolls; a component that should fill it
takes `height: 100%`. A pane is anything from 160 px to the whole screen wide, and
can be in a narrow sidebar: let it wrap.

## What a plugin imports

- `"fleet"` — the plugin API, below. It is stable: an export keeps its name and
  meaning while `api` is 1.
- `"fleet/<path>"` — any other module of the GUI, by its path in `src` without the
  extension: `"fleet/ui/SplitView"`, `"fleet/lib/workflow"`, `"fleet/panels/runs"`.
  All of the app's components are there to reuse. These are its insides, which
  may change with a fleet version; a name that is gone is a build error.
- `react`, `react-dom`, `lucide-react` (icons), `zustand`, `@xyflow/react` (graphs)
  and `yaml` — the app's own copies. Never bring another React.
- Its own files: `.ts .tsx .js .json`, `.css` (and `.module.css`), pictures and
  fonts (as data URLs), `.md .txt .html` (as text).
- Other packages from a `node_modules` in the plugin's folder (`npm install`
  there). A plugin without any is simpler to share.

An import that does not exist is a build error that names the line and, for a
module, similar ones.

### Panes

- `PaneProps` — `{ fleet?, instance? }`, a component's props.
- `usePane()` — `{ id, plugin, pane, fleet, instance, instanceRef, visible, active, window, setTitle(t), close() }`.
  Use `window` and its `document` in place of the globals: a pane may have been
  moved to a window of its own.
- `useAbout(subject)` — says which instance or fleet an `app` pane is showing
  now: going into the pane makes that the active one. (A pane of an instance or
  fleet does so by itself.)
- `useStored(key, initial)` — like `useState`, kept between runs and shared by all
  of the plugin's panes. JSON values, 8 MB in all.
- `useLoad(load, deps, { every? })` — `{ value, error, loading, reload }` of a
  promise. `load(signal)` runs again when `deps` change, on `reload()` and, with
  `every`, that many ms after it last ended while the pane is visible. New `deps`
  clear `value`; a reload keeps it until the next one is there, and a failure
  keeps it beside `error`. `loading` is true during every one: for a spinner that
  does not blink, look at `!value`.
- `openPane(plugin, pane?, { fleet?, instance?, floating?, popout?, beside?, direction? })` —
  opens a pane, also one of another plugin's. A pane of a fleet or instance
  opens for the active one unless told.
- `openAgent(title, prompt, { dir? })` — opens the user's coding agent (Claude
  Code, Codex, Gemini or Copilot, whichever the machine has) in a terminal
  tab named `title`, with the Fleet Admiral skill loaded and `prompt` as what
  the user says first. Use it to guide the user through something a button
  cannot do in one step: setting up a workflow, say. It works in `dir`, an
  absolute folder of the app's machine, or the user's home. The prompt is
  spoken in the user's name and the agent acts with their rights, so open it
  only from something they clicked, and put in it only what they would read
  and agree with: point at a guide file of your plugin for anything long.
  Without an agent it tells the user so. A tab whose agent ended, also with the
  GUI, offers to resume its conversation when the agent is Claude Code or Codex.

### The active instance

The whole window has one active instance (or fleet): what the explorer has
selected, what the inspector shows, and that of whichever panel the user is in.

- `useActive()` — `{ fleet, instance? } | undefined`.
- `useActiveInstance()` — `{ fleet, instance } | undefined`. `useActiveFleet()` — a name.
  Both are of what there is: undefined once it is deleted.
- `setActive({ fleet, instance? })` — makes one active in every panel. The same as
  `emit("active", …)`. It throws right away when there is no such instance.

### Signals

`useSignal(name, fn?)` gives a signal's latest value in a component, and runs `fn`
on every new one. `onSignal(name, fn)` listens outside of one and returns what
stops it. `lastSignal(name)` is the latest value. `emit(name, value)` tells one.

| Signal | Value | |
| --- | --- | --- |
| `active` | `{ fleet, instance? } \| undefined` | The active instance or fleet. Emitting it changes it. |
| `panel` | `{ id, kind, fleet?, instance?, plugin?, pane? } \| undefined` | The panel the user is in. |
| `agent` | `{ fleet, instance, activity, was }` | An agent started working (`AGENT_ACTIVITY_WORKING`), went idle (`…_WAITING`), has an unanswered question in a live terminal (`…_WAITING_FOR_USER`), or exited (`…_NOT_RUNNING`). Delivered for changes after the window opens, while activity is known. |
| `instance` | `{ fleet, instance, status, was }` | An instance is new (no `was`), changed status (`INSTANCE_STATUS_RUNNING`…), or is gone (no `status`). |
| `daemon` | `{ connected, remote, key }` | The connection to the daemon, or a switch to another one. |
| `theme` | `{ id, dark }` | The theme changed. |

`active` is the one of these that can be emitted. A plugin's own signals have a
colon in the name, `"my-pane:picked"`, and reach every plugin; give the type as
`emit<Picked>(…)` and `useSignal<Picked>(…)`.

What should run without any pane open goes in `activate`, an optional export:

```tsx
import { data, displayName, notify, onSignal, type PluginContext } from "fleet";

export function activate({ store }: PluginContext) {
  return onSignal("agent", ({ fleet, instance, activity }) => {
    if (activity !== "AGENT_ACTIVITY_WAITING" || !store.get("announce", true)) return;
    const i = data().state?.fleets[fleet]?.instances.find((x) => x.name === instance);
    notify("info", `${i ? displayName(i) : instance} waits for you`);
  });
}
```

It gets `{ id, dir, signal, store }`, whose `store.get(key, initial?)` and
`store.set(key, value)` are of what `useStored` keeps, and may return what undoes it, which runs
when the plugin is turned off, removed or replaced by a newer build. Undo
everything: listeners, timers, styles. `signal` is an `AbortSignal` for the same.

### Fleets and instances

The daemon pushes its state; these are live and re-render by themselves. Types
are in `proto.gen.ts` and exported from `"fleet"` (`Fleet`, `Instance`,
`InstanceRuntime`, `PrStatus`, all of them as `proto.X`).

- `useFleets()`, `useFleet(name)` — `Fleet { name, remote, instances, settings }`.
- `useInstance(ref)` — `Instance { name, displayName?, status, backend, branch?, tag?, color?, error?, createdAt?, workspaceDir?, … }`.
- `useRuntime(ref)` — `InstanceRuntime { agentTool, agentActivity, stats?, sessions, currentBranch?, prStatus?, forwardedPorts, … }`.
  Its `prStatus` is of the branch that is checked out, in all of the instance's
  repositories: `prs` (`{ number, title, url, state }`) are the open pull requests,
  or the closed and merged ones when none is open (`openCount` is 0). `checksPassed`,
  `checksTotal` and `checksSignal`, `prSignal` (`PR_SIGNAL_GREEN`…) and `review` are of
  all open ones together; for those of one, `exec` a `gh pr view`.
- `useAgentState(ref)` returns `"question"` while a supported agent has a verified open question. Claude Code's `AskUserQuestion` currently provides this signal.
  Its other values are `"working"`, `"waiting"`, `"idle"` (including an absent agent), and
  `"unknown"`. Use `agentState(ref)` outside a component or `<InstanceDot fleet instance />`
  for the explorer's indicator.
- `useData(selector)` — the whole store: `state`, `runtime` (by `refKey(ref)`),
  `config`, `jobs` (what is being created), `automation`, `forwards`, `conn`,
  `app`, `clusters`. `data()` reads it outside of a component.
- `isRemote()` — whether the daemon is on another machine.
- Helpers, with `i` an `Instance` and `rt` its runtime or undefined: `displayName(i)`,
  `branchOf(i, rt)`, `isRunning(i)`, `isStopped(i)`, `isFailed(i)`, `isBusy(i)` (these four also of
  undefined), `STATUS[i.status]` (`{ word, tone, busy }`), `colorVar(i.color)` (the user's color
  for it, a CSS value), `backendName(i.backend)`, `toolName(rt?.agentTool)`, `statsOf(i, rt)`,
  `prTag(i, rt?.prStatus)` (`{ label, tone, … }`; undefined when the user gave it a tag
  of their own); `refKey(ref)` and `parseRef(key)`; `ago(iso)`, `duration(fromIso, toIso?)`,
  `bytes(n)`, `cpu(milli)`, `memory(mb)`.

Actions ask what they have to and report by themselves, as the app's menus do:
`openInstance(ref, at?)`, `startInstance`, `stopInstance`, `toggleInstance`, `rebuildInstance`, `cloneInstance`,
`deleteInstance`, `editInstance`, `tagInstance`, `newInstance(fleet)`, `newSession(ref)`, `plainShell`, `openEditor` (VS Code
in a panel), `openDesktopEditor` (the desktop's VS Code), `openBrowser`, `openTerminal`, `openPr(ref, pr?)`, `shipPr(ref, pr?)` (which ask for one of several), `showLogs`, `portForward`, `copyIn(ref, paths)`; sessions by
`groupsOf(ref)`, `openSessionGroup(ref, group)`, `createSession`, `killSession`; panels by `openDashboard`,
`openExplorer`, `openInspector`, `openApplication(o?)` (the active instance’s application map and logs), `openFiles` (the active instance's file browser), `openActivity(o?, tab?)` (`tab` is `"jobs"`, `"runs"` or `"messages"`), `openPorts`, `openSettings`, `openFleet`, `openAutomation`,
`openWorkflow`, `openRuns`. `instanceMenu(ref)`, `fleetMenu(fleet)` and `sessionMenu(ref, group)`
are the app's context menus, for `onContextMenu={(e) => openMenu(e, instanceMenu(ref))}`.

### The daemon, instances and the web

- `rpc(method, request, { timeoutMs? })` — a unary call of `FleetService`, typed by
  its name: `await rpc("ListWorkflowRuns", { fleet, workflow: "" })`. Requests
  may leave fields out. Fields are camelCase, enums their full names, 64-bit
  numbers strings, timestamps ISO strings.
- `rpcStream(method, request, onEvent)` — a server stream: `{ done, cancel() }`.
- Errors are `BridgeError { code, message }` with a gRPC code's name;
  `errorText(e)` is the message. `attempt(async () => …)` shows one to the user.
- `exec(ref, command, { stdin?, env?, timeoutMs?, log? })` — runs a command in a running
  instance, in its workspace: a string by its shell, an array as it is. Resolves to
  `{ stdout, stderr, code, truncated }`; a code other than 0 does not throw. 30 s
  unless told. This is how to read an instance's git, files, processes or `gh`.
- `http(url, { method?, headers?, body?, timeoutMs?, binary? })` — a request from this machine
  (the window's own `fetch` only reaches the app): `{ ok, status, headers, text, json(), dataUrl }`.
- `<Terminal fleet instance session? command? onExit? />` — a live terminal in an instance: a shell, a tmux
  session to attach to, or a command. Its parent needs a height.

```tsx
import { Callout, Empty, Loading, exec, isRunning, useActiveInstance, useInstance, useLoad } from "fleet";

export function Log() {
  const ref = useActiveInstance();
  const running = isRunning(useInstance(ref));
  const log = useLoad(async () => {
    if (!ref || !running) return undefined;
    const r = await exec(ref, ["git", "log", "--oneline", "-30"]);
    if (r.code !== 0) throw new Error(r.stderr.trim());
    return r.stdout.trim().split("\n");
  }, [ref?.fleet, ref?.instance, running], { every: 10_000 });
  if (!ref) return <Empty title="No active instance" />;
  if (!running) return <Empty title="It is not running" />;
  if (log.error) return <Callout tone="danger">{log.error.message}</Callout>;
  if (!log.value) return <Loading what="the log" />;
  return <pre className="selectable">{log.value.join("\n")}</pre>;
}
```

### Components

They look and behave as the app's own. Their source is `src/ui/basic.tsx` and
`src/ui/overlay.tsx`; `src/panels/*` shows them in use.

| | |
| --- | --- |
| `Button` | `variant="default" \| "primary" \| "soft" \| "ghost" \| "danger"`, `size="sm"`, `icon`, `busy`, `tip`, and a button's own props |
| `IconButton` | `icon`, `tip` (its name), `active`, `size` |
| `Badge`, `Dot` | `tone="success" \| "warning" \| "danger" \| "info" \| "neutral" \| "accent" \| "merged" \| "ship"`; `Dot` takes `pulse` |
| `Card` | `title`, `icon`, `actions`, children |
| `KeyValue` | `rows={[["Name", node], …]}`, falsy rows left out |
| `Field` | `label`, `hint`, `error`, `inline` around one control |
| `Input`, `TextArea` | `onValue(v)` and the element's own props |
| `CommitInput` | `value`, `onCommit(v)` on enter or leaving, `validate(v)` → problem or `""` |
| `Select` | `value`, `options={[{ value, label, group?, disabled? }]}`, `onValue`; as wide as it can be |
| `Segmented` | `value`, `options={[{ value, label, tip? }]}`, `onChange` |
| `Toggle` | `checked`, `onChange`; `label` is its name for a screen reader, the one to read goes beside it |
| `CheckBox` | `checked`, `onChange`, the label as children |
| `Section`, `SettingRow`, `SwitchRow` | rows of a settings page: `title`/`label`, `hint`, children; `checked`, `onChange` |
| `Collapse` | `title`, `count`, `open`, `onToggle`, `actions` |
| `Empty` | `icon`, `title`, children, `actions`: nothing to show |
| `Callout` | `tone`, `title`, children |
| `Loading`, `Spinner` | `what`; `size` |
| `Markdown`, `Copyable`, `Kbd` | `text`; `text`, `what`; children |
| `Icon` | a Lucide icon by `name`; or import it from `lucide-react` (`size={14}` in text) |
| `Dialog` | `title`, `onClose`, `onSubmit`, `footer`, `size`, `aside` (a panel beside it); shown by `openDialog((close) => <Dialog …>)`. Without `onClose` it has no ×, and neither Escape nor a click beside it closes it |
| `confirm` `prompt` `choose` | dialogs that resolve to a boolean, a string or a value: `await confirm({ title, body, confirm, danger })` |
| `openMenu(event or element, items)` | `{ label, icon, hint, run, items, checked, disabled, tip, danger }`, `{ separator: true }`, `{ heading }` |
| `notify(level, text)` | a toast: `"info"`, `"success"`, `"warning"`, `"error"` |
| `copyText(text)`, `host` | the clipboard; the desktop (`host.openExternal(url)`, `host.pick(…)`, `host.saveText(name, text)`) |
| `cx(…)` | joins class names, leaving out falsy ones |

`data-tip="…"` on any element is a tooltip. Buttons and labels are in sentence
case: "Open folder", not "Open Folder".

### Looks

A theme is a set of CSS variables; there are light and dark ones and the user
switches at any time. Take every color from them and nothing breaks:

| | |
| --- | --- |
| Surfaces | `--bg` (a pane's), `--panel`, `--card`, `--raised`, `--sunken`, `--hover`, `--hover-soft`, `--press`, `--overlay` |
| Lines | `--border`, `--border-soft`, `--border-strong`, `--shadow` |
| Text | `--text`, `--text-strong`, `--muted`, `--faint` |
| Accent | `--accent`, `--accent-hover`, `--accent-text` (on surfaces), `--accent-fg` (on the accent), `--accent-soft`, `--accent-border` |
| Meaning | `--success --warning --danger --info --ship --merged`, each with `-soft` for a background |
| Palette | `--c-red --c-orange --c-yellow --c-green --c-cyan --c-blue --c-purple --c-pink`: instance colors, charts |
| Shape | `--r-sm --r --r-lg --r-xl` (radii), `--gap`, `--row` (a row's height; smaller in compact density), `--font`, `--mono`, `--ease` |

Classes there are: `row` (with `wrap`, `top`, `center`), `col`, `grow`, `spacer`, `truncate`,
`muted`, `faint`, `mono`, `selectable` (text can be selected; it cannot elsewhere), `prose`,
`section-label`, `tone-success`… (set `--tone` and `--tone-soft`).

Style sheets that a plugin imports apply to the window while one of its panes is
open. Name everything after the plugin (`.branches …`) or use `x.module.css`. Style
with the variables instead of redoing a component that exists. What CSS does not
reach, such as a canvas or a chart library, takes its colors from
`useTheme()`: `{ id, dark, css: { "--accent": "#…" } }`, new when the theme is.

## What it runs in

- Chromium's newest, so modern CSS and JavaScript all work. No Node: no `fs`, no
  `child_process`. Of this machine there are `host` and `http`, of instances `exec`.
- The page's security policy keeps `fetch` and pictures to the app and data URLs:
  use `http(…, { binary: true })` and its `dataUrl` for a remote picture. An
  `<iframe>` may show any web page that allows it.
- The daemon may be remote, and gone for a while: `useData((s) => s.conn?.state)` is
  `"connected"` or not, and calls reject meanwhile. After a switch to another
  daemon the fleets are others.
- A pane that throws shows its error with the app around it unharmed; one that
  does not build keeps its last version that did. Both are in the pane, in
  Settings → Plugins, in `.status/<id>.json` and in `fleet gui plugin check`.
- A save replaces the module: components start anew with fresh state. Keep in
  `useStored` what should outlive that.
- Plugins run with all the rights of the GUI, and the user turns them on and off
  in Settings → Plugins. Destructive actions deserve a `confirm`.
