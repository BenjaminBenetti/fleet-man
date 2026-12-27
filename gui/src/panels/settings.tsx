// The settings: this window's, then the daemon's configuration.
import type { IDockviewPanelProps } from "dockview-react";
import { AudioLines, Copy, Info, Keyboard, Search } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { bridge, errorText, rpc } from "../api/client";
import { copyText, host } from "../api/host";
import type { ListDeployTargetsReply } from "../api/proto.gen";
import { patchConfig } from "../actions/settings";
import { restartDaemon } from "../commands";
import { showKeys } from "../dialogs/keys";
import { DepRow, type Dep } from "../dialogs/overlays";
import { useInstalls } from "../lib/installs";
import { pickTheme, ThemePreview } from "../dialogs/themes";
import { openLocal } from "../dock/open";
import { audioNote, micChoices, micLabel, micStatusText, outputChoices, outputLabel, outputRoute, SEP } from "../lib/audio";
import { isRemote, useData, useFleets } from "../store/data";
import { attempt, notify, setPrefs, usePref } from "../store/ui";
import { allThemes, findTheme, useCurrentThemeId } from "../theme/current";
import { Badge, Button, Callout, CommitInput, cx, IconButton, Segmented, Select, Spinner } from "../ui/basic";
import { Loading } from "../ui/overlay";
import { ArmadaList } from "./armada";
import { Section, SettingRow, SwitchRow } from "./fleet";
import { KubeSection } from "./kube";
import { LayoutsPage } from "./layouts";
import { PluginsPage } from "./plugins";
import { RegistriesPage } from "./registries";
import { PAGES, type PageId } from "./settingsPages";



export function SettingsPanel({ params, api }: IDockviewPanelProps<{ section?: string }>) {
  const [page, setPage] = useState<PageId>("appearance");
  const [q, setQ] = useState("");
  const [cluster, setCluster] = useState("");
  const app = useData((s) => s.app);
  const remote = useData((s) => !!s.conn?.remote);
  const body = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (params.section && PAGES.some((p) => p[0] === params.section)) setPage(params.section as PageId);
  }, [params.section]);
  // Before the children's effects: one may scroll to what it focuses.
  useLayoutEffect(() => {
    body.current?.scrollTo(0, 0);
  }, [page, cluster]);
  const go = (p: PageId) => {
    setPage(p);
    setCluster("");
    api.updateParameters({ section: p });
  };
  const shown = PAGES.filter(([id, label, , words]) => (id !== "codespaces" || app?.hasGh) && (id !== "daemon" || !remote) && `${label} ${words}`.toLowerCase().includes(q.trim().toLowerCase()));
  return (
    <div className="page">
      <nav className="page-nav">
        <div className="search-box"><Search size={14} /><input className="input" placeholder="Search" value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => e.key === "Enter" && shown[0] && go(shown[0][0])} /></div>
        {shown.map(([id, label, Icon]) => (
          <button key={id} type="button" className={cx(page === id && "is-on")} onClick={() => go(id)}>
            <Icon size={15} /> {label}
          </button>
        ))}
      </nav>
      <div className="page-body" ref={body}>
        {page === "appearance" && <Appearance />}
        {page === "layouts" && <LayoutsPage />}
        {page === "plugins" && <PluginsPage />}
        {page === "registries" && <RegistriesPage />}
        {page === "general" && <General />}
        {page === "dotfiles" && <Dotfiles />}
        {page === "codespaces" && <Codespaces />}
        {page === "kubernetes" && <KubeSection cluster={cluster} setCluster={setCluster} />}
        {page === "browser" && <Browser />}
        {page === "microphone" && <Microphone />}
        {page === "output" && <Output />}
        {page === "status" && <StatusLines />}
        {page === "remote" && <Remote />}
        {page === "armada" && <Section id="armada" title="Armada" hint="Fleet daemons on other machines. Switch between them from the title bar."><ArmadaList /></Section>}
        {page === "tools" && <Tools />}
        {page === "daemon" && !remote && <Daemon />}
        {page === "help" && <Help />}
      </div>
    </div>
  );
}

const onOff = (v: boolean) => (v ? "on" : "off");

/** Settings the daemon stores wait for it to answer. */
function NeedsConfig({ children }: { children: ReactNode }) {
  const config = useData((s) => s.config);
  const conn = useData((s) => s.conn);
  if (config) return children;
  return conn?.state === "error" ? <Callout tone="danger">{conn.error?.message}</Callout> : <Loading what="Loading the daemon's settings…" />;
}

// ---- this window -----------------------------------------------------------------

function Appearance() {
  const id = useCurrentThemeId();
  const theme = findTheme(id) ?? allThemes()[0]!;
  const followSystem = usePref("followSystem");
  const light = usePref("lightTheme");
  const dark = usePref("darkTheme");
  const scale = usePref("uiScale");
  const density = usePref("density");
  const nativeFrame = usePref("nativeFrame");
  const termFont = usePref("termFont");
  const termFontSize = usePref("termFontSize");
  const termLineHeight = usePref("termLineHeight");
  const termCursor = usePref("termCursor");
  const termScrollback = usePref("termScrollback");
  const termWebgl = usePref("termWebgl");
  const termImages = usePref("termImages");
  const copyOnSelect = usePref("copyOnSelect");
  const themes = allThemes();
  return (
    <>
      <Section id="theme" title="Theme" hint="Saved on this device" actions={<Button size="sm" variant="soft" onClick={() => pickTheme()}>Browse {themes.length} themes…</Button>}>
        <button type="button" className="theme-current" onClick={() => pickTheme()}>
          <ThemePreview spec={theme} />
          <div>
            <b>{theme.name}</b>
            <p className="muted">{theme.description}</p>
          </div>
        </button>
        <SwitchRow label="Follow the desktop" hint="Use one theme when it is light and another when it is dark" checked={followSystem} onChange={(v) => setPrefs({ followSystem: v })} />
        {followSystem && (
          <>
            <SettingRow label="Light theme"><Select value={light} options={themes.filter((t) => !t.dark).map((t) => ({ value: t.id, label: t.name }))} onValue={(v) => setPrefs({ lightTheme: v })} /></SettingRow>
            <SettingRow label="Dark theme"><Select value={dark} options={themes.filter((t) => t.dark).map((t) => ({ value: t.id, label: t.name }))} onValue={(v) => setPrefs({ darkTheme: v })} /></SettingRow>
          </>
        )}
      </Section>
      <Section id="window" title="Window">
        <SettingRow label="Size of everything" hint="Ctrl + and Ctrl -">
          <Slider min={0.7} max={1.6} step={0.05} value={scale} format={(v) => `${Math.round(v * 100)}%`} onChange={(v) => setPrefs({ uiScale: v })} />
        </SettingRow>
        <SettingRow label="Density"><Segmented value={density} onChange={(v) => setPrefs({ density: v })} options={[{ value: "comfortable", label: "Comfortable" }, { value: "compact", label: "Compact" }]} /></SettingRow>
        <SwitchRow label="Native window frame" hint="Applies the next time the window opens" checked={nativeFrame} onChange={(v) => setPrefs({ nativeFrame: v })} />
      </Section>
      <Section id="terminal" title="Terminal">
        <SettingRow label="Font" hint="A font installed on this machine"><CommitInput value={termFont} placeholder="JetBrains Mono" onCommit={(v) => setPrefs({ termFont: v.trim() })} /></SettingRow>
        <SettingRow label="Font size"><Slider min={8} max={28} step={1} value={termFontSize} format={(v) => `${v}px`} onChange={(v) => setPrefs({ termFontSize: v })} /></SettingRow>
        <SettingRow label="Line height"><Slider min={1} max={1.8} step={0.05} value={termLineHeight} format={(v) => v.toFixed(2)} onChange={(v) => setPrefs({ termLineHeight: v })} /></SettingRow>
        <SettingRow label="Cursor"><Segmented value={termCursor} onChange={(v) => setPrefs({ termCursor: v })} options={[{ value: "block", label: "Block" }, { value: "bar", label: "Bar" }, { value: "underline", label: "Underline" }]} /></SettingRow>
        <SettingRow label="Scrollback" hint="Lines kept for shells without a session; sessions scroll in tmux"><CommitInput value={String(termScrollback)} onCommit={(v) => {
          if (/^\d+$/.test(v.trim())) setPrefs({ termScrollback: Math.min(200_000, Number(v)) });
        }} /></SettingRow>
        <SwitchRow label="Copy on select" checked={copyOnSelect} onChange={(v) => setPrefs({ copyOnSelect: v })} />
        <SwitchRow label="Draw with the graphics card" hint="Turn it off when terminals show glitches" checked={termWebgl} onChange={(v) => setPrefs({ termWebgl: v })} />
        <SwitchRow label="Images from programs" hint="Kitty graphics, as Codex draws them; needs tmux 3.4 or later in the instance" checked={termImages} onChange={(v) => setPrefs({ termImages: v })} />
      </Section>
    </>
  );
}

function Slider({ min, max, step, value, format, onChange }: { min: number; max: number; step: number; value: number; format: (v: number) => string; onChange: (v: number) => void }) {
  return (
    <div className="slider">
      <input type="range" min={min} max={max} step={step} value={value} onChange={(e) => onChange(Number(e.target.value))} />
      <span>{format(value)}</span>
    </div>
  );
}

// ---- general ---------------------------------------------------------------------

function General() {
  const config = useData((s) => s.config);
  const update = useData((s) => s.update);
  const notifyAgents = usePref("notifyAgents");
  const notifyWorkflows = usePref("notifyWorkflows");
  const clickOpens = usePref("clickOpens");
  const confirmClose = usePref("confirmClose");
  const vim = config?.general?.tmuxVimKeys ?? true;
  const help = config?.general?.showHelpText ?? true;
  return (
    <>
      <Section id="gui" title="This window">
        <SwitchRow label="Notify about agents" hint="A desktop notification when an agent starts to wait for you" checked={notifyAgents} onChange={(v) => setPrefs({ notifyAgents: v })} />
        <SwitchRow label="Notify about workflows" hint="A desktop notification when a workflow notifies you or an agent in the run asks a question. The bell counts them either way." checked={notifyWorkflows} onChange={(v) => setPrefs({ notifyWorkflows: v })} />
        <SwitchRow label="Open instances with one click" hint="Otherwise a click selects and a double click opens the shell" checked={clickOpens} onChange={(v) => setPrefs({ clickOpens: v })} />
        <SwitchRow label="Ask before closing" hint="While terminals are attached" checked={confirmClose} onChange={(v) => setPrefs({ confirmClose: v })} />
        {update && (
          <SettingRow label="Update" hint={`${update.version} is available ⚡`}>
            <Button variant="primary" size="sm" onClick={() => openLocal("update", "Update fleet")}>Update</Button>
          </SettingRow>
        )}
      </Section>
      <NeedsConfig>
        <Section id="sessions" title="Sessions">
          <SwitchRow label="Tmux vim keys" hint="Move between a session's panes with Ctrl+h/j/k/l" checked={vim} onChange={(v) => patchConfig({ general: { tmuxVimKeys: v } }, `Tmux vim keys set to ${onOff(v)}`)} />
        </Section>
        <Section id="tui" title="Terminal UI" hint="What fleet without arguments shows">
          <SwitchRow label="Show help text" checked={help} onChange={(v) => patchConfig({ general: { showHelpText: v } }, `Show help text set to ${onOff(v)}`)} />
          <TuiTheme />
        </Section>
      </NeedsConfig>
    </>
  );
}

interface TuiThemeInfo {
  name: string;
  themes: { name: string; kind: string }[];
}

function TuiTheme() {
  const [info, setInfo] = useState<TuiThemeInfo>();
  useEffect(() => void bridge().call<TuiThemeInfo>("theme.get").then(setInfo, () => undefined), []);
  if (!info) return null;
  return (
    <SettingRow label="Theme" hint="Saved on this machine's daemon">
      <div className="row end">
        <Select
          value={info.name}
          options={info.themes.map((t) => ({ value: t.name, label: t.name, group: t.kind === "light" ? "Light" : "Dark" }))}
          onValue={(v) => {
            const was = info.name;
            setInfo({ ...info, name: v });
            bridge().call("theme.set", { name: v }).then(
              () => notify("success", `Theme set to ${v}`),
              (e: unknown) => {
                setInfo({ ...info, name: was });
                notify("error", `Failed to save theme: ${errorText(e)}`);
              },
            );
          }}
        />
      </div>
    </SettingRow>
  );
}

// ---- the daemon's configuration --------------------------------------------------

function Dotfiles() {
  const d = useData((s) => s.config?.dotfiles);
  const agent = useData((s) => s.app?.agent);
  return (
    <NeedsConfig>
      <Section id="dotfiles" title="Dotfiles" hint="Cloned and installed in every new instance">
        <SettingRow label="Repository URL"><CommitInput value={d?.repo ?? ""} placeholder="https://github.com/user/dotfiles" maxLength={256} onCommit={(v) => patchConfig({ dotfiles: { repo: v.trim() } }, "Saved")} /></SettingRow>
        <SettingRow label="Install script"><CommitInput value={d?.installScript ?? ""} placeholder="install.sh" maxLength={256} onCommit={(v) => patchConfig({ dotfiles: { installScript: v.trim() } }, "Saved")} /></SettingRow>
        <SwitchRow label="Auto install" checked={!!d?.autoInstall} onChange={(v) => patchConfig({ dotfiles: { autoInstall: v } }, `Auto install dotfiles set to ${onOff(v)}`)} />
        <SettingRow label="Help me set this up" hint={agent ? `Start ${agent} on this machine with instructions` : "no agent found: install claude, codex, gemini, or copilot"}>
          <Button size="sm" disabled={!agent} onClick={() => openLocal("dotfiles-agent", "Dotfiles setup")}>{agent ? `Ask ${agent}` : "No agent"}</Button>
        </SettingRow>
      </Section>
    </NeedsConfig>
  );
}

interface Machine {
  name: string;
  displayName: string;
}

function Codespaces() {
  const c = useData((s) => s.config?.codespaces);
  const fleets = useFleets();
  const remote = fleets.find((f) => !f.remote.startsWith("file:"))?.remote ?? "";
  const [machines, setMachines] = useState<Machine[]>();
  const [problem, setProblem] = useState("");
  const load = () => {
    setMachines(undefined);
    setProblem("");
    if (!remote) return setMachines([]);
    bridge().call<{ machines: Machine[] | null }>("codespaces.machines", { remote }).then((r) => setMachines(r.machines ?? []), (e: unknown) => (setMachines([]), setProblem(errorText(e))));
  };
  useEffect(load, [remote]);
  const known = machines?.some((m) => m.name === c?.machine);
  return (
    <NeedsConfig>
      <Section id="codespaces" title="Codespaces">
        <SettingRow label="Machine" hint={problem || "What new Codespaces run on"}>
          {machines ? (
            <div className="row">
              <Select
                value={c?.machine ?? ""}
                disabled={!machines.length}
                options={[...(known ? [] : [{ value: c?.machine ?? "", label: c?.machine || "(none)" }]), ...machines.map((m) => ({ value: m.name, label: m.displayName || m.name }))]}
                onValue={(v) => void patchConfig({ codespaces: { machine: v } }, `Machine set to ${machines.find((m) => m.name === v)?.displayName ?? v}`)}
              />
            </div>
          ) : (
            <span className="row muted"><Spinner /> fetching…</span>
          )}
        </SettingRow>
      </Section>
    </NeedsConfig>
  );
}

function Browser() {
  const b = useData((s) => s.config?.browser);
  return (
    <NeedsConfig>
      <Section id="browser" title="Browser">
        <SwitchRow label="Enable multiple browsers per fleet" checked={!!b?.multipleBrowsersPerFleet} onChange={(v) => patchConfig({ browser: { multipleBrowsersPerFleet: v } }, `Multiple browsers per fleet set to ${onOff(v)}`)} />
        {!b?.multipleBrowsersPerFleet && <SwitchRow label="Auto switch" hint="Do not prompt when switching the browser to another instance" checked={!!b?.autoSwitch} onChange={(v) => patchConfig({ browser: { autoSwitch: v } }, `Auto switch set to ${onOff(v)}`)} />}
      </Section>
    </NeedsConfig>
  );
}

function Microphone() {
  const mic = useData((s) => s.config?.mic);
  const sources = useData((s) => s.micSources);
  const status = useData((s) => s.mic);
  const self = useData((s) => s.app?.micClient ?? "");
  const state = useData((s) => s.state);
  const runtime = useData((s) => s.runtime);
  const clusters = useData((s) => s.clusters);
  const [devices, setDevices] = useState<{ id: string; label: string }[]>();
  const [problem, setProblem] = useState("");
  const load = () => {
    bridge().call<{ devices: { id: string; label: string }[] | null; error?: string }>("mic.devices").then(
      (r) => {
        setProblem(r.error ?? "");
        if (!r.error) setDevices(r.devices ?? []);
      },
      (e: unknown) => setProblem(errorText(e)),
    );
    void rpc("ListMicSources", { refresh: true }).catch(() => undefined);
  };
  useEffect(() => {
    if (mic?.enabled) load();
  }, [mic?.enabled]);
  const choices = micChoices({ self, devices, sources });
  const key = `${mic?.client ?? ""}${SEP}${mic?.device ?? ""}`;
  const label = (client: string, device: string) => micLabel({ client, device }, { self, devices, sources });
  const pick = async (v: string) => {
    const [client = "", device = ""] = v.split(SEP);
    const staysHere = client === "" || client === self;
    const note = status?.state === "live" && staysHere && device !== mic?.device ? " (from the next recording — this one keeps its device)" : "";
    await patchConfig({ mic: sources ? { client, device } : { device } }, `Microphone set to ${label(client, device)}${note}`);
  };
  const note = audioNote(state, runtime, clusters);
  return (
    <NeedsConfig>
      <Section id="microphone" title="Microphone" hint="Proxy a client's microphone into instances (voice input for coding agents)">
        <SwitchRow
          label="Enabled"
          checked={!!mic?.enabled}
          onChange={(v) => patchConfig({ mic: { enabled: v } }, v ? "Microphone on — it is only opened while an instance is recording" : "Microphone off — instances no longer have a virtual microphone")}
        />
        {mic?.enabled && (
          <>
            <SettingRow label="Source" hint={micSourceNote(mic, sources, self)}>
              <div className="row">
                <Select
                  value={key}
                  options={[...(choices.some((c) => `${c.client}${SEP}${c.device}` === key) ? [] : [{ value: key, label: label(mic.client ?? "", mic.device) }]), ...choices.map((c) => ({ value: `${c.client}${SEP}${c.device}`, label: label(c.client, c.device), group: c.client ? (c.client === self ? "This machine" : c.client) : undefined }))]}
                  onValue={(v) => void pick(v)}
                />
                <IconButton tip="List devices again" icon={<AudioLines size={14} />} onClick={load} />
              </div>
            </SettingRow>
            {problem && <p className="tone-text-warning">{problem}</p>}
            <SettingRow label="Status"><span className={cx(status?.state === "live" && "tone-text-danger", status?.state === "error" && "tone-text-danger")}>{micStatusText(status, sources, self)}</span></SettingRow>
          </>
        )}
        {note && <p className="tone-text-warning">{note}</p>}
      </Section>
    </NeedsConfig>
  );
}

function micSourceNote(mic: { client?: string }, sources: { sources: { client: string; source: boolean }[] } | undefined, self: string): string {
  const now = sources?.sources.find((s) => s.source)?.client;
  const named = now && (now === self ? `${now} (this machine)` : now);
  if (!mic.client) return `follows the most recently connected client${named ? ` — now ${named}` : ""}`;
  if (sources && !sources.sources.some((s) => s.client === mic.client)) return `${mic.client} is not connected${named ? ` — ${named} records in its place` : ""}`;
  return "";
}

function Output() {
  const out = useData((s) => s.config?.output);
  const targets = useData((s) => s.outputTargets);
  const status = useData((s) => s.output);
  const state = useData((s) => s.state);
  const runtime = useData((s) => s.runtime);
  const clusters = useData((s) => s.clusters);
  const load = () => void rpc("ListOutputTargets", { refresh: true }).catch(() => undefined);
  useEffect(() => {
    if (out?.enabled) load();
  }, [out?.enabled]);
  const choices = outputChoices(targets);
  const key = `${out?.client ?? ""}${SEP}${out?.device ?? ""}`;
  const note = audioNote(state, runtime, clusters);
  return (
    <NeedsConfig>
      <Section id="output" title="Audio output" hint="Play instance audio on a connected client's speakers or headphones">
        <SwitchRow label="Enabled" checked={!!out?.enabled} onChange={(v) => patchConfig({ output: { enabled: v } }, v ? "Audio output on — select Auto or a connected client's device" : "Audio output off")} />
        {out?.enabled && (
          <>
            <SettingRow label="Output device" hint={outputRoute(out, targets)}>
              <div className="row">
                <Select
                  value={key}
                  options={[...(choices.some((c) => `${c.client}${SEP}${c.device}` === key) ? [] : [{ value: key, label: outputLabel(out, targets) }]), ...choices.map((c) => ({ value: `${c.client}${SEP}${c.device}`, label: outputLabel(c, targets) }))]}
                  onValue={(v) => {
                    const [client = "", device = ""] = v.split(SEP);
                    void patchConfig({ output: { client, device } }, `Audio output set to ${outputLabel({ client, device }, targets)}`);
                  }}
                />
                <IconButton tip="List devices again" icon={<AudioLines size={14} />} onClick={load} />
              </div>
            </SettingRow>
            {choices.length === 1 && <p className="muted">Waiting for clients to announce their output devices</p>}
            <SettingRow label="This client"><span>{status?.detail || "connecting"}</span></SettingRow>
          </>
        )}
        {note && <p className="tone-text-warning">{note}</p>}
      </Section>
    </NeedsConfig>
  );
}

function StatusLines() {
  const on = useData((s) => s.config?.claudeCode?.statusMod ?? true);
  return (
    <NeedsConfig>
      <Section id="status" title="Agent status lines">
        <SwitchRow label="Fleet status mod" hint="Show the instance and active agents in Claude Code and the Codex Fleet status provider" checked={on} onChange={(v) => patchConfig({ claudeCode: { statusMod: v } }, `Fleet status mod set to ${onOff(v)}`)} />
      </Section>
    </NeedsConfig>
  );
}

// ---- remote access ---------------------------------------------------------------

const copied = (what: string, text: string) => void copyText(text).then(() => notify("success", `${what} copied to clipboard`));

function YapManRow() {
  type Status = { state: string; detail: string };
  const [status, setStatus] = useState<Status>();
  useEffect(() => {
    // The installer can still be waiting for the local daemon at startup.
    let stopped = false;
    let timer: number;
    async function check() {
      const next = await bridge().call<Status>("mcp.yapManStatus").catch(() => ({ state: "unavailable", detail: "Could not check Yap Man on this machine" }));
      if (stopped) return;
      setStatus(next);
      timer = window.setTimeout(check, 5000);
    }
    void check();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, []);
  const state = status?.state ?? "checking…";
  return (
    <SettingRow label="Yap Man" hint={status?.detail}>
      <Badge tone={state === "connected" ? "success" : state === "not connected" ? "warning" : "neutral"}>{state}</Badge>
    </SettingRow>
  );
}

function Remote() {
  const r = useData((s) => s.config?.remoteMcp);
  const st = useData((s) => s.remoteMcp);
  const [token, setToken] = useState<string>();
  const mode = r?.fleetMode === "ssh" ? "ssh" : "gateway";
  const save = (patch: object, done: string) => patchConfig({ remoteMcp: patch }, done);
  const copyConfig = (remote: boolean) =>
    void attempt(async () => {
      const { json } = await bridge().call<{ json: string }>("mcp.config", { remote, publicUrl: st?.publicUrl ?? "" });
      copied(remote ? "Remote MCP config" : "Local MCP config", json);
    });
  const copyToken = () =>
    void attempt(async () => {
      const { token: t } = await bridge().call<{ token: string }>("daemon.token");
      if (!t) return notify("warning", "No bearer token found (set FLEET_TOKEN or ~/.fleet/mcp.token)");
      copied("Bearer token", t);
    });
  const reveal = () => void attempt(async () => setToken(token === undefined ? (await bridge().call<{ token: string }>("daemon.token")).token : undefined));
  const connected = st?.state === "REMOTE_MCP_CONN_CONNECTED";
  const conn = (url: string, none: string) =>
    connected ? url || none : st?.state === "REMOTE_MCP_CONN_CONNECTING" ? "connecting…" : st?.state === "REMOTE_MCP_CONN_ERROR" ? `error  ${st.error || "connection failed"}` : "(not connected)";
  return (
    <NeedsConfig>
      <Section id="mcp" title="Fleet MCP" hint="Drive fleet from coding agents">
        <SettingRow label="Local MCP config" hint="mcp.json for the loopback server"><Button size="sm" icon={<Copy size={13} />} onClick={() => copyConfig(false)}>Copy</Button></SettingRow>
        <YapManRow />
        {r?.enabled && (
          <SettingRow label="Remote MCP config" hint={st?.publicUrl ? "mcp.json with the public URL" : "connect to the gateway first to get a public URL"}>
            <Button size="sm" icon={<Copy size={13} />} onClick={() => (st?.publicUrl ? copyConfig(true) : notify("warning", "No public URL yet — connect to the gateway first"))}>Copy</Button>
          </SettingRow>
        )}
        <SwitchRow label="Enable Remote MCP" hint="Expose this fleet's MCP server to the internet via a fleet gateway" checked={!!r?.enabled} onChange={(v) => save({ enabled: v }, `Remote MCP set to ${onOff(v)}`)} />
        {r?.enabled && <UrlRow label="Public MCP URL" text={conn(st?.publicUrl ?? "", "connected")} url={connected ? (st?.publicUrl ?? "") : ""} none="No public MCP URL yet — connect to the gateway first" />}
      </Section>
      <Section id="fleet" title="Remote fleet">
        <SwitchRow label="Enable Remote Fleet" hint="Allow a remote fleet to control this daemon, via the gateway or an SSH tunnel" checked={!!r?.fleetEnabled} onChange={(v) => save({ fleetEnabled: v }, `Remote Fleet set to ${onOff(v)}`)} />
        {r?.fleetEnabled && (
          <>
            <SettingRow label="Reached through" hint={mode === "gateway" ? "The fleet gateway at the gateway URL below" : "An SSH tunnel — no gateway; the client registers ssh://<user>@<this host>"}>
              <Segmented value={mode} onChange={(v) => v !== mode && void save({ fleetMode: v }, `Remote Fleet via ${v === "ssh" ? "SSH" : "Gateway"}`)} options={[{ value: "gateway", label: "Gateway" }, { value: "ssh", label: "SSH" }]} />
            </SettingRow>
            {mode === "gateway" ? (
              <UrlRow label="Public gRPC URL" text={conn(st?.publicGrpcUrl ?? "", "(gateway provided no public gRPC URL)")} url={connected ? (st?.publicGrpcUrl ?? "") : ""} none="No public GRPC URL yet — connect to the gateway first" />
            ) : (
              <SettingRow label="SSH listener" hint="Clients add ssh://<user>@<this host> as a remote fleet">
                <span className={cx("selectable", st?.sshError && "tone-text-danger")}>{st?.sshError ? `error  ${st.sshError}` : st?.sshAddr ? `listening  ${st.sshAddr}` : "(starting…)"}</span>
              </SettingRow>
            )}
          </>
        )}
      </Section>
      <Section id="gateway" title="Gateway">
        <SettingRow label="Gateway URL"><CommitInput value={r?.gatewayUrl ?? ""} placeholder="https://gateway.example.com" maxLength={256} onCommit={(v) => save({ gatewayUrl: v.trim() }, "Saved")} /></SettingRow>
        <SwitchRow label="Enable Webhook" hint="Expose automation webhook triggers at the gateway public url so remote systems can fire them" checked={!!r?.webhookEnabled} onChange={(v) => save({ webhookEnabled: v }, `Webhook set to ${onOff(v)}`)} />
        {r?.webhookEnabled && <UrlRow label="Public webhook URL" text={conn(st?.publicWebhookUrl ?? "", "(gateway provided no public webhook URL)")} url={connected ? (st?.publicWebhookUrl ?? "") : ""} none="No public webhook URL yet — connect to the gateway first" />}
        <SwitchRow label="Enable Image Registry" hint="Serve the images this daemon builds to Kubernetes clusters set to Gateway delivery" checked={!!r?.imageRegistryEnabled} onChange={(v) => save({ imageRegistryEnabled: v }, `Image Registry set to ${onOff(v)}`)}>
          {r?.imageRegistryEnabled && <p className={cx("field-hint", st?.registryError && "tone-text-danger")}>{st?.publicRegistry ? `serving  clusters pull from ${hostOf(st.publicRegistry)}` : st?.registryError ? `not serving  ${st.registryError}` : "(not connected)"}</p>}
        </SwitchRow>
        {st?.gatewayVersion && <p className="faint">gateway {st.gatewayVersion}</p>}
      </Section>
      {(r?.enabled || r?.fleetEnabled) && (
        <Section id="token" title="Bearer token">
          <SettingRow label="Token" hint={token !== undefined ? <span className="mono selectable">{token || "none"}</span> : "What remote clients authenticate with"}>
            <div className="row end"><Button size="sm" variant="ghost" onClick={reveal}>{token === undefined ? "Show" : "Hide"}</Button><Button size="sm" icon={<Copy size={13} />} onClick={copyToken}>Copy bearer token</Button></div>
          </SettingRow>
        </Section>
      )}
    </NeedsConfig>
  );
}

const hostOf = (u: string) => {
  try {
    return new URL(u).host || u;
  } catch {
    return u;
  }
};

function UrlRow({ label, text, url, none }: { label: string; text: string; url: string; none: string }) {
  return (
    <SettingRow label={label}>
      <div className="row end">
        <span className={cx("mono truncate selectable", text.startsWith("error") && "tone-text-danger")} data-tip={text}>{text}</span>
        <IconButton tip={`Copy ${label}`} icon={<Copy size={13} />} onClick={() => (url ? copied(label, url) : notify("warning", none))} />
      </div>
    </SettingRow>
  );
}

// ---- tools, daemon, help ---------------------------------------------------------

const PLUGIN_PAGES: Record<string, string> = {
  aws: "https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html",
  "aws-iam-authenticator": "https://github.com/kubernetes-sigs/aws-iam-authenticator#installation",
  "gke-gcloud-auth-plugin": "https://cloud.google.com/kubernetes-engine/docs/how-to/cluster-access-for-kubectl#install_plugin",
  gcloud: "https://cloud.google.com/kubernetes-engine/docs/how-to/cluster-access-for-kubectl#install_plugin",
  kubelogin: "https://azure.github.io/kubelogin/install.html",
  "kubectl-oidc_login": "https://github.com/int128/kubelogin#setup",
  doctl: "https://docs.digitalocean.com/reference/doctl/how-to/install/",
  oci: "https://docs.oracle.com/en-us/iaas/Content/API/SDKDocs/cliinstall.htm",
};

function Tools() {
  const [local, setLocal] = useState<Dep[]>();
  const [daemon, setDaemon] = useState<ListDeployTargetsReply>();
  const [problem, setProblem] = useState("");
  const [plugins, setPlugins] = useState<Dep[]>([]);
  const clusters = useData((s) => s.clusters);
  const gen = useData((s) => s.conn?.gen);
  const remote = useData((s) => !!s.conn?.remote);
  const installed = useInstalls((s) => s.finished);
  const load = () => {
    setProblem("");
    bridge().call<Dep[]>("deps.tools").then(setLocal, () => setLocal([]));
    rpc("ListDeployTargets", {}, { timeoutMs: 30_000 }).then(
      (r) => {
        setDaemon(r);
        if (!r.hostTools.length) setProblem("fleetd tools: this fleetd is too old to report its tools");
      },
      (e: unknown) => setProblem(`fleetd tools: ${(e as { code?: string }).code === "Unimplemented" ? "this fleetd is too old to report its tools" : `could not ask fleetd: ${errorText(e)}`}`),
    );
  };
  useEffect(load, [gen, installed]);
  const wanted = useMemo(() => (clusters ?? []).map((c) => `${c.cluster?.id}|${c.cluster?.context}|${c.cluster?.kubeconfigPaths.join(":")}|${c.state}`).join(), [clusters]);
  useEffect(() => {
    let alive = true;
    void (async () => {
      const byPaths = new Map<string, NonNullable<typeof clusters>>();
      for (const c of clusters ?? []) {
        const k = (c.cluster?.kubeconfigPaths ?? []).join("\0");
        byPaths.set(k, [...(byPaths.get(k) ?? []), c]);
      }
      const out: Dep[] = [];
      for (const [k, list] of byPaths) {
        const r = await rpc("ListKubeContexts", { kubeconfigPaths: k ? k.split("\0") : [] }, { timeoutMs: 45_000 }).catch(() => undefined);
        for (const st of list) {
          const ctx = r?.contexts.find((x) => x.name === st.cluster?.context);
          if (!ctx?.plugin) continue;
          const s = st.state.replace("KUBE_CLUSTER_STATE_", "");
          const found = s === "PLUGIN_MISSING" ? false : ["UNSPECIFIED", "CHECKING", "CONTEXT_MISSING"].includes(s) ? !ctx.pluginMissing : true;
          const base = ctx.plugin.split("/").pop() ?? ctx.plugin;
          out.push({ name: base, description: `Logs in to ☸ ${st.cluster?.displayName || st.cluster?.id}.`, found, installUrl: PLUGIN_PAGES[base.toLowerCase()] ?? "https://kubernetes.io/docs/reference/access-authn-authz/authentication/#client-go-credential-plugins" });
        }
      }
      if (alive) setPlugins(out);
    })();
    return () => {
      alive = false;
    };
  }, [wanted]);
  const where = daemon?.host && remote ? `on fleetd @ ${daemon.host}` : "on fleetd's host";
  return (
    <>
      <Section id="tools-local" title="This machine" actions={<Button size="sm" variant="ghost" onClick={load}>Check again</Button>}>
        {local ? local.map((d) => <DepRow key={d.name} d={d} />) : <Loading what="Checking…" />}
      </Section>
      <Section id="tools-daemon" title={where[0]!.toUpperCase() + where.slice(1)}>
        {!daemon && !problem && <Loading what="checking the tools where fleetd runs…" />}
        {problem && <p className="tone-text-warning">{problem}</p>}
        {daemon?.hostTools.map((t) => <DepRow key={t.name} d={t} />)}
        {plugins.map((p) => <DepRow key={p.name + p.description} d={p} />)}
      </Section>
    </>
  );
}

function Daemon() {
  const conn = useData((s) => s.conn);
  const [level, setLevel] = useState("all");
  return (
    <Section id="daemon" title="Fleet daemon" hint={conn?.serverVersion ? `Version ${conn.serverVersion}` : "dev build"}>
      <SettingRow label="Logs" hint="Follow ~/.fleet/fleet.log">
        <div className="row end">
          <Segmented value={level} onChange={setLevel} options={[{ value: "all", label: "All" }, { value: "error", label: "Error" }, { value: "warn", label: "Warn" }, { value: "info", label: "Info" }]} />
          <Button size="sm" onClick={() => openLocal("daemon-log", `fleet.log (${level})`, level)}>Open</Button>
        </div>
      </SettingRow>
      <SettingRow label="Restart daemon" hint="Relaunch fleetd from this program. Instances and sessions keep running."><Button size="sm" onClick={() => void restartDaemon()}>Restart</Button></SettingRow>
      <SettingRow label="Reconnect"><Button size="sm" onClick={() => void attempt(() => bridge().call("daemon.reconnect"))}>Reconnect</Button></SettingRow>
    </Section>
  );
}

function Help() {
  const app = useData((s) => s.app);
  const conn = useData((s) => s.conn);
  const mcp = useData((s) => s.remoteMcp);
  return (
    <>
      <Section id="help" title="Help">
        <SettingRow label="Run doctor" hint={app?.agent ? `Start ${app.agent} on this machine to diagnose your setup` : "no agent found: install claude, codex, gemini, or copilot"}>
          <Button size="sm" disabled={!app?.agent} onClick={() => openLocal("doctor", "Doctor")}>Run</Button>
        </SettingRow>
        <SettingRow label="Keyboard shortcuts"><Button size="sm" icon={<Keyboard size={13} />} onClick={() => showKeys()}>Show</Button></SettingRow>
      </Section>
      <Section id="about" title="About">
        <SettingRow label="GUI"><span className="selectable">{app?.version || "dev"}</span></SettingRow>
        {isRemote() && conn?.gateway && <SettingRow label="Gateway"><span className="selectable">{mcp?.gatewayVersion || "?"}</span></SettingRow>}
        <SettingRow label="Daemon"><span className="selectable">{conn?.serverVersion || "dev"}</span></SettingRow>
        <SettingRow label="Files"><span className="mono selectable">{app?.fleetDir}</span></SettingRow>
        <SettingRow label="Project"><Button size="sm" variant="ghost" icon={<Info size={13} />} onClick={() => void host.openExternal("https://github.com/BenjaminBenetti/fleet-man")}>GitHub</Button></SettingRow>
      </Section>
    </>
  );
}

