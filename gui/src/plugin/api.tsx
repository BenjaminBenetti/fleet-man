// The module that plugins import as "fleet". It is public: what it exports keeps
// its name and its meaning (PLUGINS.md, internal/gui/plugins.APIVersion). All
// other modules can be imported too, as "fleet/<path>", and may change.
import { useContext, useMemo } from "react";
import { bridge } from "../api/client";
import { activeSubject, makeActive, type Subject } from "../dock/active";
import { refKey, type Ref } from "../lib/instance";
import { PaneOverlay, TermHost } from "../panels/group";
import { termMenu, useTerminal } from "../panels/simple";
import { useData } from "../store/data";
import { useUI } from "../store/ui";
import { FleetTerminal } from "../term/terminal";
import { cssOf } from "../theme/resolve";
import { currentTheme, resolved, useCurrentThemeId } from "../theme/current";
import { PaneContext, useInPane } from "./pane";

// ---- panes --------------------------------------------------------------------------

export { usePane, useAbout, useStored, useLoad, type Loading as Loadable, type Pane } from "./pane";
export type { PaneProps, PluginContext } from "./store";
export { openPane } from "./open";
export { openAgent } from "./agent";

// ---- the active instance, and signals ---------------------------------------------------

export { emit, lastSignal, onSignal, useSignal, type Signals } from "./signals";
export type { Subject };

/** What is active: an instance, or a fleet when there is no `instance`. */
export function useActive(): Subject | undefined {
  const selection = useUI((s) => s.selection);
  const state = useData((s) => s.state);
  const { fleet, instance } = activeSubject(selection, state) ?? {};
  return useMemo(() => (fleet ? { fleet, ...(instance ? { instance } : {}) } : undefined), [fleet, instance]);
}

/** The active instance, undefined while none is. */
export function useActiveInstance(): Ref | undefined {
  const s = useActive();
  return useMemo(() => (s?.instance ? { fleet: s.fleet, instance: s.instance } : undefined), [s]);
}

/** The active fleet's name: the active instance's, too. */
export const useActiveFleet = (): string | undefined => useActive()?.fleet;

/** Makes an instance or a fleet the active one, in every panel. */
export const setActive = makeActive;

// ---- fleets and instances ------------------------------------------------------------------

export { data, isRemote, useData, useFleet, useFleets, useInstance, useRuntime } from "../store/data";
export {
  ago, backendName, branchOf, bytes, colorVar, cpu, displayName, duration, isBusy, isFailed, isRunning, isStopped, memory, parseRef, prTag, refKey, STATUS, statsOf, toolName, type Activity, type Ref, type Tone,
} from "../lib/instance";
export { agentState, InstanceDot, useAgentState } from "./agentState";
export {
  cloneInstance, copyIn, deleteInstance, editInstance, newInstance, newSession, openBrowser, openDesktopEditor, openEditor, openInstance, openPr, openTerminal, plainShell, portForward, rebuildInstance, shipPr, showLogs, startInstance, stopInstance, tagInstance,
  toggleInstance,
} from "../actions/instances";
export { createSession, groupsOf, killSession, openSessionGroup } from "../actions/sessions";
export { fleetMenu, instanceMenu, sessionMenu } from "../actions/menus";
export { openActivity, openApplication, openAutomation, openDashboard, openExplorer, openFiles, openFleet, openInspector, openPorts, openRuns, openSettings, openWorkflow } from "../dock/open";

// ---- the daemon -----------------------------------------------------------------------------

export { BridgeError, errorText, rpc, rpcStream, type DeepPartial, type Stream } from "../api/client";
export type * as proto from "../api/proto.gen";
export type { Fleet, FleetSettings, Instance, InstanceRuntime, InstanceStatus, AgentActivity, PrStatus, State, ServerStreamMethods, UnaryMethods } from "../api/proto.gen";

export interface ExecResult {
  stdout: string;
  stderr: string;
  code: number;
  /** There was more output than is kept. */
  truncated: boolean;
}

/** Runs a command in a running instance, in its workspace folder: words as they
 * are, a string by its shell. A code other than 0 does not throw. */
export function exec(ref: Ref, command: string | string[], opts: { stdin?: string; env?: Record<string, string>; timeoutMs?: number; /** Keep it in the daemon's log. */ log?: boolean } = {}): Promise<ExecResult> {
  return bridge().call<ExecResult>("instance.exec", { fleet: ref.fleet, instance: ref.instance, argv: typeof command === "string" ? ["sh", "-c", command] : command, ...opts });
}

export interface HttpResult {
  status: number;
  ok: boolean;
  url: string;
  headers: Record<string, string>;
  /** Empty when `binary` was asked for; then there is `dataUrl`. */
  text: string;
  dataUrl: string;
  json: <T>() => T;
}

/** Makes an HTTP request from this machine, past what the window's own fetch may
 * reach: other origins, and those that do not expect a browser. */
export async function http(url: string, opts: { method?: string; headers?: Record<string, string>; /** An object is sent as JSON. */ body?: unknown; timeoutMs?: number; binary?: boolean } = {}): Promise<HttpResult> {
  const json = opts.body !== undefined && typeof opts.body !== "string";
  const r = await bridge().call<{ status: number; headers: Record<string, string>; body: string; url: string }>("http.fetch", {
    url,
    method: opts.method ?? (opts.body === undefined ? "GET" : "POST"),
    headers: { ...(json ? { "Content-Type": "application/json" } : {}), ...opts.headers },
    body: json ? JSON.stringify(opts.body) : ((opts.body as string | undefined) ?? ""),
    timeoutMs: opts.timeoutMs ?? 0,
    binary: !!opts.binary,
  });
  const text = opts.binary ? "" : r.body;
  return {
    status: r.status, ok: r.status >= 200 && r.status < 300, url: r.url, headers: r.headers, text,
    dataUrl: opts.binary ? `data:${r.headers["content-type"] ?? "application/octet-stream"};base64,${r.body}` : "",
    json: <T,>() => JSON.parse(text) as T,
  };
}

// ---- components -----------------------------------------------------------------------------

export {
  Badge, Button, Callout, Card, CheckBox, Collapse, CommitInput, Copyable, cx, Dot, Empty, Field, IconButton, Input, Kbd, KeyValue, Segmented, Select, Spinner, TextArea, Toggle, type Option,
} from "../ui/basic";
export { choose, confirm, Dialog, Loading, openMenu, prompt, type MenuItem } from "../ui/overlay";
export { Markdown } from "../ui/Markdown";
export { Section, SettingRow, SwitchRow } from "../panels/fleet";
export { attempt, notify, openDialog } from "../store/ui";
export { copyText, host } from "../api/host";
export { Icon } from "./icon";

interface TerminalProps {
  fleet: string;
  instance: string;
  /** A tmux session to attach to. Without one it is a shell of its own. */
  session?: string;
  /** A command to run in place of the shell. */
  command?: string[];
  /** What there is to do when it ended. */
  onExit?: (code: number) => void;
}

/** A terminal in an instance. It fills its parent, which has to have a height. */
export function Terminal(p: TerminalProps) {
  return <Attached key={[refKey(p), p.session ?? "", ...(p.command ?? [])].join("\0")} {...p} />;
}

function Attached({ fleet, instance, session = "", command, onExit }: TerminalProps) {
  const { api } = useInPane("Terminal");
  const t = useTerminal(() => new FleetTerminal({ method: "pty.attach", params: { fleet, instance, session, ...(command?.length ? { command } : {}) } }), api, (s) => s.state === "exited" && onExit?.(s.exit.code));
  if (!t.term) return null;
  return (
    <div className="pane is-only">
      <TermHost t={t.term} onMenu={() => termMenu(t.term!)} />
      <PaneOverlay state={t.state} t={t.term} onClose={() => api.close()} closeLabel="Close" />
    </div>
  );
}

// ---- theme ----------------------------------------------------------------------------------

export interface Theme {
  id: string;
  dark: boolean;
  /** The CSS variables' values ("--accent"), for what CSS does not reach. */
  css: Record<string, string>;
}

/** The theme in use. Style sheets have its colors as variables. */
export function useTheme(): Theme {
  const id = useCurrentThemeId();
  const posed = useContext(PaneContext)?.theme;
  return useMemo(() => {
    const t = posed ? resolved(posed) : currentTheme();
    return { id: t.spec.id, dark: t.spec.dark, css: cssOf(t) };
  }, [id, posed]);
}
