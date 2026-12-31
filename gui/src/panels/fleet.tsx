// A fleet's settings. Every control saves as soon as it changes.
import type { IDockviewPanelProps } from "dockview-react";
import { Bot, Box, Boxes, Cloud, GripVertical, HardDrive, House, LayoutPanelLeft, Plus, RefreshCw, Trash2, Workflow } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { BridgeError, errorText, rpc } from "../api/client";
import type { CacheUsage, CoderParameter, Fleet, FleetSettings, GetCoderTemplateParamsReply, ListAcceleratorsReply } from "../api/proto.gen";
import { patchFleet, saved } from "../actions/settings";
import { deleteFleet } from "../actions/instances";
import { buildkitNote, problemWith } from "../dialogs/instance";
import { captureLayout, editLayout, LayoutThumb } from "../dialogs/layouts";
import { openAutomation } from "../dock/open";
import { bytes } from "../lib/instance";
import { layoutPanes } from "../lib/splitTree";
import { acceleratorOptions, instanceMemoryLimitText, mountPreview, mergeCoder, parseInstanceMemoryLimit, syncedWith } from "../lib/fleetSettings";
import { useData, useFleet, isRemote } from "../store/data";
import { attempt, notify, openDialog } from "../store/ui";
import { Badge, Button, Callout, CommitInput, cx, Empty, Field, IconButton, Input, Select, Spinner, Toggle } from "../ui/basic";
import { dragged, dropOn, endDrag, reorder, startDrag } from "../ui/dnd";
import { confirm, Dialog } from "../ui/overlay";

const SECTIONS = [
  ["agents", "Agents", Bot],
  ["instances", "Instances", House],
  ["layouts", "Layouts", LayoutPanelLeft],
  ["mounts", "Custom mounts", HardDrive],
  ["caching", "Caching", Boxes],
  ["coder", "Coder", Cloud],
] as const;

export function FleetPanel({ params }: IDockviewPanelProps<{ fleet: string; section?: string }>) {
  const f = useFleet(params.fleet);
  const body = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (params.section) body.current?.querySelector(`#fleet-${params.section}`)?.scrollIntoView();
  }, [params.section, !f]);
  if (!f) return <Empty icon={<Box size={22} />} title={`Fleet ${params.fleet} not found`} />;
  return (
    <div className="page">
      <nav className="page-nav">
        {SECTIONS.map(([id, label, Icon]) => (
          <button key={id} type="button" onClick={() => body.current?.querySelector(`#fleet-${id}`)?.scrollIntoView({ behavior: "smooth" })}>
            <Icon size={15} /> {label}
          </button>
        ))}
        <hr />
        <button type="button" onClick={() => openAutomation(f.name)}><Workflow size={15} /> Automation</button>
      </nav>
      <div className="page-body" ref={body}>
        <header className="page-head">
          <h1>{f.name}</h1>
          <p className="muted selectable">{f.remote}</p>
        </header>
        <AgentsSection f={f} />
        <LayoutsSection f={f} />
        <MountsSection f={f} />
        <CachingSection f={f} />
        <CoderSection f={f} />
        <p className="faint">Mounts apply on supported backends only. Changes reach instances that are created or rebuilt afterwards.</p>
        <div className="row">
          <Button variant="danger" icon={<Trash2 size={14} />} onClick={() => void deleteFleet(f)}>Delete fleet…</Button>
        </div>
      </div>
    </div>
  );
}

export function Section({ id, title, hint, actions, children }: { id: string; title: ReactNode; hint?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className="section" id={id}>
      <header>
        <div className="grow">
          <h2>{title}</h2>
          {hint && <p className="muted">{hint}</p>}
        </div>
        {actions}
      </header>
      <div className="section-body">{children}</div>
    </section>
  );
}

/** A setting that is on or off: its name, what it does, its switch. */
export function SwitchRow({ label, hint, checked, onChange, disabled, children, warn }: { label: ReactNode; hint?: ReactNode; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean; children?: ReactNode; warn?: ReactNode }) {
  const [busy, setBusy] = useState<boolean>();
  useEffect(() => setBusy(undefined), [checked]);
  // The save's answer comes back as a state change; until then the switch
  // shows what was asked for.
  useEffect(() => {
    if (busy === undefined) return;
    const t = setTimeout(() => setBusy(undefined), 6000);
    return () => clearTimeout(t);
  }, [busy]);
  return (
    <div className="setting">
      <div className="grow">
        <div className="setting-label">
          {label}
          {warn && <span className="tone-text-warning">⚠ {warn}</span>}
        </div>
        {hint && <p className="field-hint">{hint}</p>}
        {children}
      </div>
      <Toggle
        label={typeof label === "string" ? label : undefined}
        checked={busy ?? checked}
        disabled={disabled}
        onChange={(v) => {
          setBusy(v);
          void Promise.resolve(onChange(v) as unknown as Promise<boolean> | undefined).then((ok) => ok === false && setBusy(undefined));
        }}
      />
    </div>
  );
}

/** A setting with a control under or beside its name. */
export function SettingRow({ label, hint, children, wide }: { label: ReactNode; hint?: ReactNode; children: ReactNode; wide?: boolean }) {
  return (
    <div className={cx("setting", wide && "is-wide")}>
      <div className="grow">
        <div className="setting-label">{label}</div>
        {hint && <p className="field-hint">{hint}</p>}
      </div>
      <div className="setting-control">{children}</div>
    </div>
  );
}

// ---- agents ------------------------------------------------------------------------

function AgentsSection({ f }: { f: Fleet }) {
  const s = f.settings;
  const [detecting, setDetecting] = useState(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  const home = useRef("");
  home.current = s?.homeDir ?? "";
  const detect = async () => {
    if (home.current.trim() || detecting || !f.remote) return;
    setDetecting(true);
    try {
      const r = await rpc("InspectRepo", { remoteUrl: f.remote, branch: "", detectHomeDir: true }, { timeoutMs: 300_000 });
      if (alive.current && r.homeDir && !home.current.trim()) await patchFleet(f.name, { homeDir: r.homeDir });
    } catch {
      // The default serves.
    }
    if (alive.current) setDetecting(false);
  };
  const any = !!(s?.claudeCodeMount || s?.codexMount || s?.auggieMount || s?.ghMount);
  useEffect(() => {
    if (any) void detect();
  }, []);
  const mount = (key: "claudeCodeMount" | "codexMount" | "auggieMount" | "ghMount") => async (v: boolean) => {
    const ok = await patchFleet(f.name, { [key]: v });
    if (ok && v) void detect();
    return ok;
  };
  const on = [s?.claudeCodeMount, s?.codexMount, s?.auggieMount].filter(Boolean).length;
  return (
    <>
      <Section id="fleet-agents" title={<>Agents <span className="faint">{on} of 3</span></>} hint="Coding agents installed in every instance, sharing one login per fleet">
        <SwitchRow label="Claude" hint="Install Claude Code and mount its shared home" checked={!!s?.claudeCodeMount} onChange={mount("claudeCodeMount")} />
        <SwitchRow label="Codex" hint="Install Codex and mount its shared home" checked={!!s?.codexMount} onChange={mount("codexMount")} />
        <SwitchRow label="Auggie" hint="Install Auggie and mount its shared home" checked={!!s?.auggieMount} onChange={mount("auggieMount")} />
        <SwitchRow label="Fleet MCP" hint="Give the agents in this fleet's instances fleet's MCP tools" warn="exposes full control" checked={!!s?.fleetMcp} onChange={(v) => patchFleet(f.name, { fleetMcp: v })} />
      </Section>
      <Section id="fleet-instances" title="Instances">
        <SwitchRow label="GitHub CLI mount" hint="Mount the GitHub CLI's login" checked={!!s?.ghMount} onChange={mount("ghMount")} />
        <SettingRow label="Home directory" hint={detecting ? <span className="row"><Spinner size={12} /> detecting home dir…</span> : "Where the mounts go inside the instances"}>
          <CommitInput value={s?.homeDir ?? ""} placeholder="/home/vscode" maxLength={256} onCommit={(v) => patchFleet(f.name, { homeDir: v.trim() || null })} />
        </SettingRow>
        <SettingRow label="Memory limit (GB)" hint="Set a memory limit for instances in this fleet. Blank is no limit.">
          <CommitInput
            data-instance-memory-limit
            inputMode="decimal"
            value={instanceMemoryLimitText(s?.instanceMemoryLimitGb)}
            placeholder="No limit"
            validate={(v) => {
              const gb = parseInstanceMemoryLimit(v);
              return typeof gb === "string" ? gb : "";
            }}
            onCommit={(v) => {
              const gb = parseInstanceMemoryLimit(v);
              if (typeof gb === "number") void patchFleet(f.name, { instanceMemoryLimitGb: gb });
            }}
          />
        </SettingRow>
        <AcceleratorSetting fleet={f.name} value={s?.accelerator ?? ""} />
        <SwitchRow
          label="Prefer fleet launch"
          hint={`Open the browser on the Fleet Launch page even when devcontainer.json names a start page${s?.preferFleetLaunch === undefined ? ". Not chosen yet: opening a browser asks." : ""}`}
          checked={!!s?.preferFleetLaunch}
          onChange={(v) => patchFleet(f.name, { preferFleetLaunch: v })}
        />
        <SwitchRow
          label="Auto-start telemetry"
          hint="Collect telemetry on running instances before opening Application. Instances you turned off stay off."
          checked={!!s?.autoStartTelemetry}
          onChange={(v) => patchFleet(f.name, { autoStartTelemetry: v })}
        />
      </Section>
    </>
  );
}

function AcceleratorSetting({ fleet, value }: { fleet: string; value: string }) {
  const gen = useData((s) => s.conn?.gen);
  const [reply, setReply] = useState<ListAcceleratorsReply>();
  const [retry, setRetry] = useState(0);
  const [error, setError] = useState("");
  const [unsupported, setUnsupported] = useState(false);
  const enabled = !!value;
  useEffect(() => {
    let live = true;
    setError("");
    setUnsupported(false);
    setReply(undefined);
    rpc("ListAccelerators", {}, { timeoutMs: 15_000 }).then(
      (result) => live && setReply(result),
      (e: unknown) => {
        if (!live) return;
        setUnsupported(e instanceof BridgeError && e.code === "Unimplemented");
        setError(errorText(e));
      },
    );
    return () => { live = false; };
  }, [gen, retry]);
  const choices = acceleratorOptions(value, reply?.devices);
  const checking = !reply && !error;
  return (
    <>
      <SwitchRow
        label="Attach an accelerator"
        hint={unsupported ? "Update the Fleet daemon to attach an accelerator." : "Request GPU access for new instances. Rebuild existing instances to apply this change."}
        checked={enabled}
        disabled={checking || unsupported}
        onChange={(on) => patchFleet(fleet, { accelerator: on ? "auto" : "" })}
      />
      {enabled && !unsupported && (
        <SettingRow
          label="Accelerator"
          wide
          hint="Auto requests one GPU on Docker or Kubernetes. Specific devices apply to Docker only. Managed providers use their own hardware."
        >
          <div className="row">
            <Select aria-label="Accelerator" options={choices} value={value} disabled={choices.length === 1} onValue={(accelerator) => void patchFleet(fleet, { accelerator })} />
            <IconButton size="sm" tip="Refresh accelerators" icon={<RefreshCw size={13} />} disabled={checking} busy={checking} onClick={() => setRetry(retry + 1)} />
          </div>
          {(error || reply?.unavailableReason) && <p role="status" className="field-hint tone-text-warning">{error || reply?.unavailableReason}</p>}
        </SettingRow>
      )}
    </>
  );
}

// ---- layouts ------------------------------------------------------------------------

function LayoutsSection({ f }: { f: Fleet }) {
  const presets = f.settings?.layoutPresets ?? [];
  const [over, setOver] = useState("");
  const list = `layouts:${f.name}`;
  const order = (names: string[]) => void attempt(() => saved("automation.order", { fleet: f.name, kind: "layouts", names }), "Failed to save: ");
  const move = (name: string, before: string | undefined) => order(reorder(presets.map((p) => p.name), name, before));
  const remove = async (name: string) => {
    if (await confirm({ title: "Remove layout preset", body: `Remove the preset ${name}? Sessions made from it stay.`, confirm: "Remove", danger: true }))
      void attempt(() => saved("layout.delete", { fleet: f.name, name }), "Failed to save: ");
  };
  return (
    <Section
      id="fleet-layouts"
      title={<>Layouts <span className="faint">{presets.length}</span></>}
      hint="Split layouts with commands to start new sessions from. Drag to order them."
      actions={
        <>
          <Button size="sm" onClick={() => void captureLayout(f.name)}>Capture a session…</Button>
          <Button size="sm" variant="soft" icon={<Plus size={14} />} onClick={() => editLayout(f.name)}>New</Button>
        </>
      }
    >
      <div className="layout-list">
        {presets.map((p) => {
          const panes = p.paneCommands.length || layoutPanes(p.layout) || 1;
          return (
            <div
              key={p.name}
              className={cx("layout-item", over === p.name && "is-drop")}
              draggable
              onDragStart={(e) => startDrag(e, { kind: "order", list, name: p.name }, p.name)}
              onDragEnd={endDrag}
              onDragOver={(e) => {
                const d = dragged(e);
                if (d?.kind !== "order" || d.list !== list) return;
                e.preventDefault();
                setOver(p.name);
              }}
              onDragLeave={() => setOver("")}
              onDrop={(e) => {
                const d = dragged(e);
                setOver("");
                if (d?.kind !== "order" || d.list !== list || d.name === p.name) return;
                e.preventDefault();
                order(dropOn(presets.map((x) => x.name), d.name, p.name));
              }}
              onClick={() => editLayout(f.name, p)}
              tabIndex={0}
              onKeyDown={(e) => {
                if (e.target !== e.currentTarget) return;
                if (e.key === "Enter") editLayout(f.name, p);
                const i = presets.indexOf(p);
                if (e.altKey && e.key === "ArrowLeft" && i > 0) move(p.name, presets[i - 1]!.name);
                if (e.altKey && e.key === "ArrowRight" && i < presets.length - 1) move(p.name, presets[i + 2]?.name);
              }}
            >
              <LayoutThumb layout={p.layout} panes={panes} commands={p.paneCommands} />
              <div className="row">
                <GripVertical size={13} className="faint" />
                <span className="grow truncate">{p.name}</span>
                <span className="faint">{panes === 1 ? "1 pane" : `${panes} panes`}</span>
                <IconButton size="sm" tip="Remove" icon={<Trash2 size={13} />} onClick={(e) => (e.stopPropagation(), void remove(p.name))} />
              </div>
            </div>
          );
        })}
      </div>
      {presets.length === 0 && <p className="muted">No presets yet</p>}
    </Section>
  );
}

// ---- mounts --------------------------------------------------------------------------

function MountsSection({ f }: { f: Fleet }) {
  const clusters = useData((s) => s.clusters);
  const runtime = useData((s) => s.runtime);
  const mounts = f.settings?.customMounts ?? [];
  const folders = f.settings?.customMountHostFolders ?? {};
  const synced = syncedWith(f, clusters);
  const paused = useMemo(
    () => [...new Set(f.instances.flatMap((i) => {
      const s = runtime[`${f.name}/${i.name}`]?.shareSync;
      return s?.state === "SHARE_SYNC_STATE_PAUSED" ? s.reason.split("; ").filter(Boolean) : [];
    }))],
    [f, runtime],
  );
  const edit = (path?: string) => openDialog((close) => <MountDialog f={f} path={path} folder={path ? (folders[path] ?? "") : ""} suffix={synced} onClose={close} />);
  const remove = async (path: string) => {
    if (await confirm({ title: "Remove mount", body: `Stop mounting ${path} in new instances? Its data stays on the daemon host.`, confirm: "Remove", danger: true }))
      void attempt(() => saved("mount.remove", { fleet: f.name, path }), "Failed to save: ");
  };
  return (
    <Section
      id="fleet-mounts"
      title={<>Custom mounts <span className="faint">{mounts.length}</span></>}
      hint="Folders every instance of the fleet shares"
      actions={<Button size="sm" variant="soft" icon={<Plus size={14} />} onClick={() => edit()}>Add mount</Button>}
    >
      {paused.map((p) => <Callout key={p} tone="warning">sync paused: {p}</Callout>)}
      <div className="list">
        {mounts.map((m) => (
          <div key={m} className="list-row is-clickable" onClick={() => edit(m)}>
            <HardDrive size={14} className="faint" />
            <span className="mono">{m}</span>
            <span className="faint truncate">→ {folders[m] || mountPreview(f.name, m)}{synced}</span>
            <span className="spacer" />
            {folders[m] && <Badge>host folder</Badge>}
            <IconButton size="sm" tip="Remove" icon={<Trash2 size={13} />} onClick={(e) => (e.stopPropagation(), void remove(m))} />
          </div>
        ))}
      </div>
      {mounts.length === 0 && <p className="muted">None yet</p>}
    </Section>
  );
}

function MountDialog({ f, path: old, folder: oldFolder, suffix, onClose }: { f: Fleet; path?: string; folder: string; suffix: string; onClose: () => void }) {
  const [path, setPath] = useState(old ?? "");
  const [folder, setFolder] = useState(oldFolder);
  const [problems, setProblems] = useState<{ path?: string; folder?: string }>({});
  const [busy, setBusy] = useState(false);
  const save = async () => {
    const p = { path: old ? "" : await problemWith("mountPath", path), folder: folder.trim() ? await problemWith("hostFolder", folder) : "" };
    setProblems(p);
    if (p.path || p.folder) return;
    setBusy(true);
    try {
      await saved("mount.set", { fleet: f.name, path, hostFolder: folder.trim(), add: !old });
      onClose();
    } catch (e) {
      const why = errorText(e);
      setProblems(why.endsWith("is already mounted") ? { path: why } : { folder: `not saved: ${why}` });
      setBusy(false);
    }
  };
  const p = path.trim() || "/opt/data";
  return (
    <Dialog
      title={old ? `Mount ${old}` : "New mount"}
      onClose={onClose}
      onSubmit={() => void save()}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" busy={busy} onClick={() => void save()}>Save</Button>
        </>
      }
    >
      <Field label="Path inside the instances" error={problems.path}>
        <Input data-autofocus={old ? undefined : ""} disabled={!!old} placeholder="/opt/data" maxLength={256} value={path} onValue={setPath} />
      </Field>
      <Field
        label="Host folder (optional)"
        error={problems.folder}
        hint={
          folder.trim()
            ? `A folder on the daemon host (${isRemote() ? "not this computer" : "this computer"}), bound as it is; fleet does not create it.`
            : <>Empty keeps it in <span className="mono">{mountPreview(f.name, p)}</span>{suffix}</>
        }
      >
        <Input data-autofocus={old ? "" : undefined} placeholder="/data/big" maxLength={512} value={folder} onValue={setFolder} />
      </Field>
    </Dialog>
  );
}

// ---- caching -------------------------------------------------------------------------

const CACHES = [
  { key: "buildkitServer", service: "buildkit", label: "Buildkit server", hint: "A shared build cache for the fleet's dev containers", rpc: "DeleteBuildkitCache", done: "Build cache cleared" },
  { key: "debCacheServer", service: "debcache", label: "Deb package cache", hint: "Cache apt downloads", rpc: "DeleteDebCache", done: "Deb cache cleared" },
  { key: "imageCacheServer", service: "imagecache", label: "Docker image cache", hint: "Cache pulls from Docker Hub inside Docker-in-Docker instances", rpc: "DeleteImageCache", done: "Image cache cleared" },
] as const satisfies { key: keyof FleetSettings; service: string; label: string; hint: string; rpc: string; done: string }[];

function CachingSection({ f }: { f: Fleet }) {
  const s = f.settings;
  const clusters = useData((st) => st.clusters);
  const [usage, setUsage] = useState<CacheUsage[]>([]);
  const [unavailable, setUnavailable] = useState<string[]>([]);
  const [clearing, setClearing] = useState("");
  const [loading, setLoading] = useState(false);
  const gen = useRef(0);
  const load = () => {
    const g = ++gen.current;
    setLoading(true);
    rpc("GetCacheUsage", { fleet: f.name }, { timeoutMs: 35_000 })
      .then((r) => g === gen.current && (setUsage(r.caches), setUnavailable(r.unavailable)), () => undefined)
      .finally(() => g === gen.current && setLoading(false));
  };
  const key = CACHES.map((c) => s?.[c.key]).join();
  useEffect(load, [f.name, key]);
  const clear = async (c: (typeof CACHES)[number]) => {
    if (!(await confirm({ title: `Delete the ${c.label.toLowerCase()}'s data?`, body: "Everything cached is removed; it fills up again as it is used.", confirm: "Delete cache", danger: true }))) return;
    setClearing(c.service);
    try {
      await rpc(c.rpc, { fleet: f.name }, { timeoutMs: 300_000 });
      notify("success", c.done);
      load();
    } catch (e) {
      notify("error", `Delete cache failed: ${errorText(e)}`);
    }
    setClearing("");
  };
  const ids = new Set(f.instances.map((i) => i.kubeCluster).filter(Boolean));
  const notes = (clusters ?? []).filter((c) => ids.has(c.cluster?.id ?? "")).map(buildkitNote).filter(Boolean);
  return (
    <Section
      id="fleet-caching"
      title={<>Caching <span className="faint">{CACHES.filter((c) => s?.[c.key]).length} of 3</span></>}
      actions={<IconButton tip="Refresh usage" icon={loading ? <Spinner /> : <RefreshCw size={14} />} onClick={load} />}
    >
      {CACHES.map((c) => (
        <SwitchRow key={c.key} label={c.label} hint={c.hint} checked={!!s?.[c.key]} disabled={!!clearing} onChange={(v) => patchFleet(f.name, { [c.key]: v })}>
          {s?.[c.key] && (
            <div className="cache">
              {c.service === "buildkit" && notes.map((n) => <p key={n} className="tone-text-warning">⚠ {n}</p>)}
              {usage.filter((u) => u.service === c.service).map((u) => <Usage key={u.location + u.cluster} u={u} />)}
              <Button size="sm" variant="danger" busy={clearing === c.service} disabled={!!clearing} onClick={() => void clear(c)}>{clearing === c.service ? "Clearing…" : "Delete cache"}</Button>
            </div>
          )}
        </SwitchRow>
      ))}
      {unavailable.map((u) => <p key={u} className="faint">{u}</p>)}
    </Section>
  );
}

export function Usage({ u }: { u: CacheUsage }) {
  const used = Number(u.usedBytes);
  const cap = Number(u.capacityBytes);
  const pct = cap > 0 ? Math.trunc((used * 100) / cap) : 0;
  return (
    <div className="usage">
      <div className="row">
        <span className="truncate">☸ {u.location}</span>
        <span className="spacer" />
        <span className="muted">{bytes(used)}{cap > 0 && ` of ${bytes(cap)} (${pct}%)`}{u.state && u.state !== "ready" && ` · ${u.state}`}</span>
      </div>
      {cap > 0 && <div className={cx("meter", pct >= 90 && "is-full")}><span style={{ width: `${Math.min(100, pct)}%` }} /></div>}
      {u.warning && <p className="tone-text-warning">⚠ {u.warning}</p>}
    </div>
  );
}

// ---- coder ---------------------------------------------------------------------------

function CoderSection({ f }: { f: Fleet }) {
  const s = f.settings;
  const template = s?.coderTemplate ?? "";
  const params = s?.coderParameters ?? [];
  const [fetched, setFetched] = useState<{ template: string; presets: string[] }>();
  const [busy, setBusy] = useState(false);
  const gen = useRef(0);
  const live = useRef(s);
  live.current = s;
  const fetchParams = async (t: string, say: boolean) => {
    const g = ++gen.current;
    if (say) notify("info", "Fetching template parameters…");
    setBusy(true);
    let reply: GetCoderTemplateParamsReply;
    try {
      reply = await rpc("GetCoderTemplateParams", { template: t }, { timeoutMs: 30_000 });
    } catch (e) {
      if (g === gen.current) {
        setBusy(false);
        notify("error", `Failed to fetch parameters: ${errorText(e)}`);
      }
      return;
    }
    if (g !== gen.current) return;
    setBusy(false);
    if (live.current?.coderTemplate !== t) return;
    setFetched({ template: t, presets: reply.presets });
    const merged = mergeCoder(live.current?.coderParameters ?? [], live.current?.coderPreset ?? "", reply);
    const patch: Parameters<typeof patchFleet>[1] = {};
    if (merged.paramsChanged) patch.coderParameters = merged.parameters;
    if (merged.presetDropped) patch.coderPreset = null;
    const done = `Loaded ${reply.parameters.length} parameters, ${reply.presets.length} presets`;
    if (Object.keys(patch).length) await patchFleet(f.name, patch, done);
    else notify("success", done);
  };
  useEffect(() => {
    if (template) void fetchParams(template, false);
    return () => void gen.current++;
  }, [f.name]);
  const commitTemplate = async (v: string) => {
    const t = v.trim();
    if (!t) {
      if (!(await patchFleet(f.name, { coderTemplate: null, coderPreset: null, coderParameters: [] }))) return;
      gen.current++;
      setBusy(false);
      setFetched(undefined);
      return;
    }
    if (await patchFleet(f.name, { coderTemplate: t })) void fetchParams(t, true);
  };
  const setParam = (p: CoderParameter, value: string) => patchFleet(f.name, { coderParameters: params.map((x) => (x.name === p.name ? { ...x, value: value.trim() } : x)) });
  const presets = fetched?.template === template ? fetched.presets : undefined;
  return (
    <Section id="fleet-coder" title={<>Coder <span className="faint">{template || "no template"}</span></>} hint="How workspaces are made when instances deploy to Coder">
      <SettingRow label="Workspace" hint="Workspaces are named <prefix|fleet>-<instance>, truncated to 32 chars">
        <CommitInput
          value={s?.coderWorkspaceName ?? ""}
          placeholder={f.name}
          maxLength={64}
          onCommit={async (v) => {
            const p = v.trim() ? await problemWith("coderWorkspace", v) : "";
            if (p) throw new Error(`Invalid workspace name: ${p}`);
            await patchFleet(f.name, { coderWorkspaceName: v.trim().toLowerCase() || null });
          }}
        />
      </SettingRow>
      <SettingRow label="Template">
        <div className="row">
          <CommitInput value={template} placeholder="not set" maxLength={128} onCommit={commitTemplate} />
          <IconButton tip="Fetch its parameters again" disabled={!template || busy} icon={busy ? <Spinner /> : <RefreshCw size={14} />} onClick={() => void fetchParams(template, true)} />
        </div>
      </SettingRow>
      {template && (
        <SettingRow label="Preset" hint={presets ? undefined : busy ? "fetching…" : "Fetch the template's parameters to choose one"}>
          <Select
            value={s?.coderPreset ?? ""}
            disabled={!presets}
            options={[{ value: "", label: "(none)" }, ...[...new Set([...(presets ?? []), ...(s?.coderPreset ? [s.coderPreset] : [])])].map((p) => ({ value: p, label: p }))]}
            onValue={(v) => void patchFleet(f.name, { coderPreset: v || null })}
          />
        </SettingRow>
      )}
      {params.map((p) => (
        <SettingRow key={p.name} label={p.displayName || p.name} hint={p.description}>
          <CommitInput value={p.value} placeholder={p.defaultValue ? `${p.defaultValue} (default)` : "not set"} maxLength={256} onCommit={(v) => setParam(p, v)} />
        </SettingRow>
      ))}
      {params.length > 0 && <p className="field-hint">Variables: {"${GIT_URL}"} = fleet repo URL, {"${GIT_BRANCH}"} = git branch (blank = default), {"${INSTANCE_NAME}"} = workspace name</p>}
    </Section>
  );
}

