import { Anchor, Bell, CircleAlert, Command as CommandIcon, Globe2, LayoutTemplate, Maximize, Mic, Minus, Palette as PaletteIcon, Radio, Save, Settings, Ship, Sparkles, Square, Volume2, X, Zap, Copy as Restore } from "lucide-react";
import { useEffect, useState } from "react";
import { bridge } from "./api/client";
import { host, mac, type WindowState } from "./api/host";
import { openInstance, reportCreated } from "./actions/instances";
import { cpu, memory, statsOf } from "./lib/instance";
import { checkLogin } from "./actions/automation";
import { patchConfig } from "./actions/settings";
import { pruneLayouts } from "./actions/sessions";
import { armadaMenu } from "./actions/armada";
import { commands } from "./commands";
import { closePanels, switchDock, switchLayout } from "./dock/dock";
import { currentLayout, saveLayoutAs, updateLayout } from "./actions/layouts";
import { openActivity, openLocal, openQuestion, openRuns, openSettings } from "./dock/open";
import { Dock } from "./dock/Shell";
import { pickTheme } from "./dialogs/themes";
import { paneItems } from "./plugin/open";
import { Overlays } from "./dialogs/overlays";
import { data, onSwitch, useData, useFleets, type Conn } from "./store/data";
import { notify, ui, usePref, useUI } from "./store/ui";
import { useJobs } from "./store/jobs";
import { markRead, useUnread } from "./store/notifications";
import { announce } from "./lib/notifications";
import { Badge, Button, cx, Dot, IconButton, Spinner } from "./ui/basic";
import { DialogHost, MenuHost, openMenu, Toaster } from "./ui/overlay";
import { openPalette, Palette } from "./ui/Palette";

export function App() {
  const loaded = useUI((s) => s.prefsLoaded);
  const scale = usePref("uiScale");
  useEffect(() => void host.zoom(scale), [scale]);
  useEffect(() => startWatchers(), []);
  return (
    <div className="app">
      <TitleBar />
      <Banners />
      <main className="app-main">{loaded && <Dock />}</main>
      <StatusBar />
      <DialogHost />
      <Overlays />
      <Palette />
      <MenuHost />
      <Toaster />
    </div>
  );
}

/** Follows the daemon's state for what no panel owns. */
function startWatchers(): () => void {
  let pruned = Date.now() + 5000;
  let switched = false;
  let chosen = false;
  const stop = useData.subscribe((s, prev) => {
    if (s.state && s.state !== prev.state) {
      reportCreated();
      checkLogin();
    }
    if (s.runtime !== prev.runtime && Date.now() > pruned) {
      pruned = Date.now() + 10000;
      pruneLayouts();
    }
    if (s.state !== prev.state && s.state) closeGone();
    if (s.conn !== prev.conn && s.conn?.state === "connected" && switched) {
      switched = false;
      notify("success", `Switched to ${s.armada.entries.find((e) => e.current)?.name ?? "local"}`);
    }
    if (s.state && s.config && s.app && !chosen) {
      chosen = true;
      void chooseMachine();
    }
    if (s.runtime !== prev.runtime) announceAgents(s.runtime, prev.runtime);
    if (s.notifications !== prev.notifications) announceNotifications(s.notifications, prev.notifications);
  });
  const off = onSwitch(() => {
    pruned = Date.now() + 5000;
    switched = true;
    chosen = false;
    useUI.setState({ selection: undefined, marked: [], focusFleet: undefined, lastGroup: {} });
    switchDock();
  });
  return () => {
    stop();
    off();
  };
}

/** Codespaces need a machine type: the first one serves until one is chosen. */
async function chooseMachine(): Promise<void> {
  const { config, app, state } = data();
  const remote = Object.values(state?.fleets ?? {}).find((f) => !f.remote.startsWith("file:"))?.remote;
  if (!app?.hasGh || !remote || config?.codespaces?.machine) return;
  try {
    const { machines } = await bridge().call<{ machines: { name: string }[] }>("codespaces.machines", { remote });
    if (machines[0] && !data().config?.codespaces?.machine) await patchConfig({ codespaces: { machine: machines[0].name } });
  } catch {
    // Settings → Codespaces says why.
  }
}

/** Closes the panels of instances and fleets that are gone. */
function closeGone(): void {
  const fleets = data().state?.fleets ?? {};
  closePanels((kind, p) => {
    const fleet = p["fleet"] as string | undefined;
    if (!fleet || !["group", "desktop", "shell", "logs", "editor", "fleet", "automation", "workflow", "runs", "plugin"].includes(kind)) return false;
    if (!fleets[fleet]) return true;
    const inst = p["instance"] as string | undefined;
    return !!inst && !fleets[fleet].instances.some((i) => i.name === inst);
  });
}

/** Tells the desktop about an agent that waits for its user. */
function announceAgents(next: ReturnType<typeof data>["runtime"], prev: ReturnType<typeof data>["runtime"]): void {
  if (!ui().prefs.notifyAgents) return;
  for (const [key, rt] of Object.entries(next)) {
    const was = prev[key]?.agentActivity;
    if (rt.agentActivity !== "AGENT_ACTIVITY_WAITING" || was !== "AGENT_ACTIVITY_WORKING" || ui().activeDoc.hasFocus()) continue;
    const n = new Notification(key, { body: "The agent is waiting for you" });
    n.onclick = () => {
      void host.window("focus");
      const at = key.indexOf("/");
      openInstance({ fleet: key.slice(0, at), instance: key.slice(at + 1) });
    };
  }
}

/** A question opens its asking terminal. Everything else opens its run. */
function announceNotifications(next: ReturnType<typeof data>["notifications"], prev: ReturnType<typeof data>["notifications"]): void {
  const gen = data().conn?.gen;
  announce(next, prev, ui().prefs.notifyWorkflows, (w) => {
    if (data().conn?.gen !== gen) return;
    void host.window("focus");
    markRead([w.id]);
    if (w.questionId) void openQuestion(w.fleet, w.workflow, w.runId, w.stage, w.round, w.questionId);
    else openRuns(w.fleet, w.workflow, w.runId);
  });
}

// ---- title bar -----------------------------------------------------------------

function TitleBar() {
  const [win, setWin] = useState<WindowState>();
  useEffect(() => {
    void host.window("state").then(setWin);
    return host.onWindowState(setWin);
  }, []);
  const custom = !mac && !host.init.nativeFrame;
  return (
    <header className={cx("titlebar", mac && "is-mac")} onDoubleClick={(e) => e.target === e.currentTarget && void host.window("maximize")}>
      <span className="logo">fleet</span>
      <VersionChain />
      <RemoteIndicator />
      <ConnectionButton />
      <span className="spacer drag" />
      <button type="button" className="search-button" onClick={openPalette}>
        <CommandIcon size={14} />
        <span className="truncate">Command palette</span>
        <kbd className="kbd">{mac ? "⌘⇧P" : "Ctrl+Shift+P"}</kbd>
      </button>
      <span className="spacer drag" />
      <MicBadge />
      <IconButton tip="Layouts" icon={<LayoutTemplate size={15} />} onClick={(e) => openMenu(e.currentTarget, layoutMenu())} />
      <IconButton tip="Theme" icon={<PaletteIcon size={15} />} onClick={() => pickTheme()} />
      <Messages />
      <IconButton tip="Settings" icon={<Settings size={15} />} onClick={() => openSettings()} />
      {custom && (
        <span className="window-buttons">
          <button type="button" aria-label="Minimize" onClick={() => void host.window("minimize")}><Minus size={14} /></button>
          <button type="button" aria-label="Maximize" onClick={() => void host.window("maximize")}>{win?.maximized ? <Restore size={12} /> : <Square size={12} />}</button>
          <button type="button" aria-label="Close" className="is-close" onClick={() => void host.window("close")}><X size={15} /></button>
        </span>
      )}
    </header>
  );
}

function layoutMenu() {
  const current = currentLayout();
  return [
    { heading: "Layouts" },
    ...ui().prefs.layouts.map((l) => ({ label: l.name, icon: <LayoutTemplate size={14} />, checked: l.name === current, run: () => void switchLayout(l) })),
    { label: "Default", icon: <LayoutTemplate size={14} />, run: () => void switchLayout("default") },
    { separator: true },
    ...(current ? [{ label: `Update ${current}`, icon: <Save size={14} />, tip: "Replace it with the panels open now", run: () => void updateLayout(current) }] : []),
    { label: "Save this layout…", icon: <Save size={14} />, run: () => void saveLayoutAs() },
    { label: "Manage layouts…", icon: <Settings size={14} />, run: () => void openSettings("layouts") },
    { separator: true },
    { heading: "Panels" },
    ...commands().filter((c) => c.panel).map((c) => ({ label: c.title, icon: c.icon, hint: c.keys, run: c.run })),
    ...paneItems("app"),
    { separator: true },
    { label: "Full screen", icon: <Maximize size={14} />, hint: "F11", run: () => void host.window("fullscreen") },
  ];
}

/** The versions between this GUI and the daemon, as the TUI writes them. */
function VersionChain() {
  const app = useData((s) => s.app);
  const conn = useData((s) => s.conn);
  const gateway = useData((s) => s.remoteMcp?.gatewayVersion);
  if (!app) return null;
  const self = app.version || "dev";
  const server = conn?.serverVersion;
  let hops = [self];
  if (conn?.gateway) hops = [self, gateway || "?", server || "dev"];
  else if (conn?.remote) hops = [self, server || "dev"];
  else if (server && server !== app.version && app.version) hops = [self, server];
  const text = hops.length > 1 && hops.every((h) => h === hops[0]) ? `${hops[0]} x${hops.length}` : hops.join(" → ");
  return <span className="faint version" data-tip="This GUI, and the fleet daemon it is on">{text}</span>;
}

function RemoteIndicator() {
  const want = useData((s) => {
    const r = s.config?.remoteMcp;
    return !!r?.gatewayUrl.trim() && (r.enabled || (!!r.fleetEnabled && r.fleetMode !== "ssh") || !!r.webhookEnabled || !!r.imageRegistryEnabled);
  });
  const st = useData((s) => s.remoteMcp);
  if (!want) return null;
  const ok = st?.state === "REMOTE_MCP_CONN_CONNECTED";
  return (
    <span className={cx("remote-indicator is-clickable", ok ? "tone-success" : "tone-danger")} data-tip={ok ? "Remote access is connected" : `Remote access is not connected${st?.error ? `: ${st.error}` : ""}`} onClick={() => openSettings("remote")}>
      <Radio size={14} />
    </span>
  );
}

const CONN_TONE: Record<Conn["state"], "success" | "warning" | "danger"> = { connected: "success", connecting: "warning", error: "danger" };

function ConnectionButton() {
  const conn = useData((s) => s.conn);
  const entry = useData((s) => s.armada.entries.find((e) => e.current));
  const up = useData((s) => s.bridgeUp);
  const state = up ? conn?.state ?? "connecting" : "error";
  return (
    <button type="button" className="conn-button" data-tip={conn?.error?.message ?? "The fleet daemon this window is on"} onClick={(e) => openMenu(e.currentTarget, armadaMenu())}>
      <Dot tone={CONN_TONE[state]} pulse={state === "connecting"} />
      <span className="truncate">{entry?.name ?? "local"}</span>
      {entry?.badge && <span className="faint">{entry.badge}</span>}
    </button>
  );
}

function MicBadge() {
  const mic = useData((s) => s.mic);
  if (mic?.state !== "live") return null;
  return (
    <Badge tone="warning" title={`${(mic.instances ?? []).join(", ")} is recording this machine's microphone`} onClick={() => openSettings("microphone")}>
      <Mic size={11} /> MIC
    </Badge>
  );
}

/** The bell: the workflow notifications not read yet, by count, then
 * warnings and errors. It opens the Activity tab that shows them. */
function Messages() {
  const n = useUI((s) => s.messages.filter((m) => m.level === "error" || m.level === "warning").length);
  const unread = useUnread().length;
  const tip = [unread && `${unread} workflow ${unread === 1 ? "notification" : "notifications"}`, n && `${n} warnings and errors`].filter(Boolean).join(", ") || "Messages";
  return (
    <span className="bell">
      <IconButton tip={tip} icon={<Bell size={15} />} active={unread + n > 0} onClick={() => openActivity(undefined, unread ? "runs" : n ? "messages" : undefined)} />
      {unread > 0 && <span className="bell-count" data-notifications>{unread > 99 ? "99+" : unread}</span>}
    </span>
  );
}

// ---- banners ---------------------------------------------------------------------

function Banners() {
  const up = useData((s) => s.bridgeUp);
  const ready = useData((s) => s.ready);
  const conn = useData((s) => s.conn);
  const update = useData((s) => s.update);
  const [hidden, setHidden] = useState("");
  return (
    <>
      {ready && !up && (
        <div className="banner tone-danger">
          <CircleAlert size={15} /> The GUI's bridge went away. Reconnecting…
        </div>
      )}
      {up && conn?.state === "error" && (
        <div className="banner tone-danger">
          <CircleAlert size={15} />
          <span className="truncate selectable">Error: {conn.error?.message}</span>
          <span className="spacer" />
          <Button size="sm" onClick={() => void bridge().call("daemon.reconnect")}>Retry</Button>
          {!conn.remote && <Button size="sm" onClick={() => openLocal("doctor", "Doctor")}>Doctor</Button>}
        </div>
      )}
      {update && update.version !== hidden && (
        <div className="banner tone-info">
          <Sparkles size={15} /> A new version: {update.version} is available
          <span className="spacer" />
          <Button size="sm" variant="primary" onClick={() => openLocal("update", "Update")}>Update</Button>
          <IconButton size="sm" tip="Not now" icon={<X size={13} />} onClick={() => setHidden(update.version)} />
        </div>
      )}
    </>
  );
}

// ---- status bar --------------------------------------------------------------------

function StatusBar() {
  const conn = useData((s) => s.conn);
  const jobs = useJobs((s) => s.jobs);
  const active = useData((s) => s.jobs);
  const runtime = useData((s) => s.runtime);
  const fleets = useFleets();
  const forwards = useData((s) => s.forwards);
  const automation = useData((s) => s.automation);
  const agent = useData((s) => s.agent);
  const output = useData((s) => s.output);
  const last = useUI((s) => s.messages[0]);
  // Desktop preparation is tracked by this client, outside ActiveJobs.
  const running = Object.keys(active).length + jobs.filter((j) => j.desktop && j.state === "running").length;
  const mine = jobs.find((j) => j.state === "running");
  const stats = fleets.flatMap((f) => f.instances.flatMap((i) => statsOf(i, runtime[`${f.name}/${i.name}`]) ?? []));
  const nf = Object.values(forwards).reduce((n, l) => n + l.length, 0);
  const agents = automation.reduce((n, a) => n + a.running, 0);
  const queued = automation.reduce((n, a) => n + a.queued, 0);
  return (
    <footer className="statusbar">
      <span className="status-item is-clickable" onClick={() => openActivity(undefined, running ? "jobs" : undefined)}>
        {running > 0 ? (
          <>
            <Spinner size={12} /> {running === 1 ? (mine?.title ?? Object.keys(active)[0]) : `${running} jobs`}
            {mine?.step && running === 1 ? <span className="faint">{mine.step}</span> : null}
          </>
        ) : (
          <span className={cx("truncate", last?.level === "error" && "tone-text-danger")}>{last?.text ?? (conn?.state === "connected" ? "Ready" : "Connecting…")}</span>
        )}
      </span>
      <span className="spacer" />
      {agents + queued > 0 && <span className="status-item" data-tip="Automation agents"><Zap size={12} /> {agents} running{queued ? `, ${queued} queued` : ""}</span>}
      {nf > 0 && <span className="status-item is-clickable" data-tip="Port forwards" onClick={() => commands().find((c) => c.id === "ports")?.run()}><Globe2 size={12} /> {nf}</span>}
      {agent?.state === "active" && <span className="status-item" data-tip="This machine's SSH agent is lent to the daemon"><Anchor size={12} /> agent</span>}
      {output?.detail && <span className="status-item" data-tip={output.detail}><Volume2 size={12} /></span>}
      {stats.length > 0 && (
        <span className="status-item" data-tip="All instances">
          {cpu(stats.reduce((a, s) => a + s.cpuMillicores, 0))} · {memory(stats.reduce((a, s) => a + s.memoryMb, 0))}
        </span>
      )}
      {conn?.remote && <span className="status-item status-url" data-tip={conn.endpoint.url}><Ship size={12} /> <span className="truncate">{conn.endpoint.url}</span></span>}
    </footer>
  );
}
