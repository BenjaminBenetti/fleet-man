import { Bot, ChevronRight, CircleDot, Filter, Hand, Monitor, Network, Plus, Search, Settings2, TerminalSquare, Workflow, X, Zap } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import type { DragEvent, KeyboardEvent, MouseEvent } from "react";
import type { DesktopSession, Fleet, Instance, InstanceRuntime } from "../api/proto.gen";
import { editItem, itemMenu } from "../actions/automation";
import { copyIn, newInstance, newSession, openInstance, tagInstance } from "../actions/instances";
import { pathOf } from "../api/host";
import { desktopMenu, fleetMenu, instanceMenu, sessionMenu, treeKey } from "../actions/menus";
import { openDesktop } from "../actions/desktops";
import { desktopLabel } from "../lib/desktops";
import { newFleet } from "../dialogs/newFleet";
import { openAutomation, openFleet } from "../dock/open";
import { activity, branchOf, clusterName, colorVar, displayName, isBusy, isRunning, prBadges, refKey, shipped, STATUS, statsOf, stepLabel, targetLabel, toolName, type Ref } from "../lib/instance";
import { kubeNotes, usable } from "../lib/kube";
import { sessionGroups, type SessionGroup } from "../lib/sessions";
import { openSessionGroup } from "../actions/sessions";
import { savedLayouts, useData, useFleets } from "../store/data";
import { rowKey, rowsUp } from "../lib/selection";
import { groupKey, select, setPrefs, ui, useActiveKey, usePref, useUI, type Selection } from "../store/ui";
import { Badge, Button, cx, Dot, Empty, IconButton, Input, Spinner } from "../ui/basic";
import { dragged, dropOn, endDrag, hasFiles, inSavedOrder, startDrag } from "../ui/dnd";
import { openMenu } from "../ui/overlay";
import { BackendIcon } from "../dialogs/instance";
import { PrBadges } from "./pr";

/** What a row is, for the arrow keys. */
export interface Row {
  key: string;
  sel: Selection;
  toggle?: () => void;
  expanded?: boolean;
  open?: () => void;
  menu?: () => ReturnType<typeof instanceMenu>;
}

const toggleFleet = (name: string) => setPrefs({ collapsedFleets: { ...ui().prefs.collapsedFleets, [name]: !ui().prefs.collapsedFleets[name] } });

export function toggleInstanceRow(r: Ref): void {
  const key = refKey(r);
  setPrefs({ expanded: { ...ui().prefs.expanded, [key]: !ui().prefs.expanded[key] } });
}

export function ExplorerPanel() {
  const all = useFleets();
  const runtime = useData((s) => s.runtime);
  const state = useData((s) => s.state);
  const conn = useData((s) => s.conn);
  const endpoint = conn?.endpoint.key ?? "";
  const order = usePref("fleetOrder")?.[endpoint];
  const fleets = useMemo(() => inSavedOrder(all, order), [all, order]);
  const drag = useFleetDrag(endpoint, fleets);
  const collapsed = usePref("collapsedFleets");
  const expanded = usePref("expanded");
  const auto = usePref("automationMode");
  const selection = useUI((s) => s.selection);
  const focusFleet = useUI((s) => s.focusFleet);
  const [query, setQuery] = useState("");
  const [onlyRunning, setOnlyRunning] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const focused = focusFleet && fleets.some((f) => f.name === focusFleet) ? focusFleet : undefined;

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    return fleets
      .filter((f) => !focused || f.name === focused)
      .map((f) => {
        if (!q && !onlyRunning) return f;
        const named = f.name.toLowerCase().includes(q);
        const instances = f.instances.filter(
          (i) =>
            (!onlyRunning || isRunning(i) || isBusy(i)) &&
            (named || `${displayName(i)} ${i.name} ${i.tag ?? ""} ${branchOf(i, runtime[`${f.name}/${i.name}`])}`.toLowerCase().includes(q) ||
              sessionGroups(i.name, runtime[`${f.name}/${i.name}`], []).some((g) => g.id.toLowerCase().includes(q)) ||
              runtime[`${f.name}/${i.name}`]?.desktops?.some((d) => `${d.name} ${desktopLabel(d)}`.toLowerCase().includes(q))),
        );
        return { ...f, instances };
      })
      .filter((f) => f.instances.length > 0 || (!q && !onlyRunning) || (!!q && f.name.toLowerCase().includes(q)));
  }, [fleets, runtime, query, onlyRunning, focused]);

  const rows: Row[] = [];
  for (const f of visible) {
    rows.push({ key: `f:${f.name}`, sel: { kind: "fleet", fleet: f.name }, toggle: () => toggleFleet(f.name), expanded: !collapsed[f.name], open: () => toggleFleet(f.name) });
    if (collapsed[f.name] && !query) continue;
    if (auto[f.name]) {
      for (const list of ["triggers", "agents", "workflows"] as const) {
        for (const item of collapsed[`${f.name}/${list}`] ? [] : (f.settings?.[list] ?? [])) {
          const sel: Selection = { kind: "automation", fleet: f.name, list, name: item.name };
          rows.push({ key: rowKey(sel), sel, open: () => editItem(f.name, list, item.name) });
        }
      }
      continue;
    }
    for (const i of f.instances) {
      const r = { fleet: f.name, instance: i.name };
      rows.push({ key: `i:${refKey(r)}`, sel: { kind: "instance", ...r }, toggle: isRunning(i) ? () => toggleInstanceRow(r) : undefined, expanded: !!expanded[refKey(r)], open: () => openInstance(r) });
      if (!expanded[refKey(r)] || !isRunning(i)) continue;
      for (const g of sessionGroups(i.name, runtime[refKey(r)], savedLayouts(state, r))) {
        rows.push({ key: `s:${refKey(r)}/${g.id}`, sel: { kind: "session", ...r, group: g.id }, open: () => openSessionGroup(r, g) });
      }
      for (const d of runtime[refKey(r)]?.desktops ?? []) {
        const sel: Selection = { kind: "desktop", ...r, desktop: d.id };
        rows.push({ key: rowKey(sel), sel, open: () => openDesktop(r, d) });
      }
      rows.push({ key: `n:${refKey(r)}`, sel: { kind: "new-session", ...r }, open: () => newSession(r) });
    }
  }

  // A selected row that is collapsed, switched away or deleted leaves the
  // selection to the nearest row above it that is still there.
  const shown = useRef(new Set<string>());
  const keys = rows.map((x) => x.key).join("\n");
  useEffect(() => {
    const now = new Set(keys.split("\n"));
    const was = shown.current;
    shown.current = now;
    if (!selection || query || onlyRunning || now.has(rowKey(selection)) || !was.has(rowKey(selection))) return;
    select(rowsUp(selection).find((x) => now.has(rowKey(x))));
  }, [keys]);

  const keydown = (e: KeyboardEvent) => {
    if ((e.target as HTMLElement).tagName === "INPUT" || e.ctrlKey || e.metaKey || e.altKey) return;
    const at = selection ? rows.findIndex((x) => x.key === rowKey(selection)) : -1;
    const row = rows[at];
    // A hidden row is left from the nearest one above it.
    const from = selection ? (rowsUp(selection).map((s) => rows.findIndex((x) => x.key === rowKey(s))).find((n) => n >= 0) ?? -1) : -1;
    const go = (n: number) => {
      const next = rows[Math.max(0, Math.min(rows.length - 1, n))];
      if (!next) return;
      select(next.sel);
      root.current?.querySelector(`[data-row="${CSS.escape(next.key)}"]`)?.scrollIntoView({ block: "nearest" });
    };
    const nextInstance = (step: 1 | -1) => {
      for (let n = from + step; n >= 0 && n < rows.length; n += step) if (rows[n]!.sel.kind === "instance") return go(n);
    };
    // A focused button is pressed.
    if ((e.key === "Enter" || e.key === " ") && (e.target as HTMLElement).closest("button")) return;
    if (e.key === "ArrowDown" || e.key === "j") go(from + 1);
    else if (e.key === "ArrowUp" || e.key === "k") go(from < 0 ? 0 : from - (at < 0 ? 0 : 1));
    else if (e.key === "J") nextInstance(1);
    else if (e.key === "K") nextInstance(-1);
    else if (e.key === "Home") go(0);
    else if (e.key === "End") go(rows.length - 1);
    else if ((e.key === "ArrowRight" || e.key === "l") && row?.toggle && !row.expanded) row.toggle();
    else if ((e.key === "ArrowLeft" || e.key === "h") && row) {
      if (row.toggle && row.expanded) row.toggle();
      else {
        const s = row.sel;
        const parent = rowsUp(s)[1];
        if (parent) select(parent);
      }
    } else if (e.key === " " && row) (row.toggle ?? row.open)?.();
    else if (e.key === "Enter" && row) row.open?.();
    else if (e.key === "/") root.current?.querySelector<HTMLInputElement>(".explorer-search input")?.focus();
    else if (!treeKey(e, row?.sel)) return;
    e.preventDefault();
    e.stopPropagation();
  };

  return (
    <div className="explorer" ref={root} tabIndex={0} onKeyDown={keydown} data-keys="tree">
      <div className="explorer-tools">
        <div className="explorer-search">
          <Search size={13} />
          <Input placeholder="Filter" value={query} onValue={setQuery} onKeyDown={(e) => e.key === "Escape" && (setQuery(""), root.current?.focus())} />
          {query && <IconButton size="sm" tip="Clear" icon={<X size={12} />} onClick={() => setQuery("")} />}
        </div>
        <IconButton size="sm" tip={onlyRunning ? "Show all instances" : "Only running instances"} active={onlyRunning} icon={<Filter size={14} />} onClick={() => setOnlyRunning(!onlyRunning)} />
        <IconButton size="sm" tip="New fleet (n)" icon={<Plus size={15} />} onClick={() => newFleet()} />
      </div>
      {focused && (
        <div className="explorer-focus">
          <CircleDot size={13} /> Only {focused}
          <span className="spacer" />
          <Button size="sm" variant="ghost" onClick={() => useUI.setState({ focusFleet: undefined })}>Show all</Button>
        </div>
      )}
      <div className="tree" role="tree">
        {visible.map((f) => (
          <FleetRows key={f.name} fleet={f} open={!collapsed[f.name] || !!query} selection={selection} drag={visible.length > 1 ? drag : undefined} />
        ))}
        {state && fleets.length === 0 && (
          <Empty icon={<Network size={22} />} title="No fleets yet" actions={<Button variant="primary" icon={<Plus size={15} />} onClick={() => newFleet()}>New fleet</Button>}>
            A fleet is a repository and the instances that work on it.
          </Empty>
        )}
        {state && fleets.length > 0 && visible.length === 0 && <p className="tree-note">Nothing matches.</p>}
        {!state && <p className="tree-note">{conn?.state === "error" ? conn.error?.message : <><Spinner /> Connecting…</>}</p>}
      </div>
      <Totals />
    </div>
  );
}

function Totals() {
  const runtime = useData((s) => s.runtime);
  const stats = useFleets().flatMap((f) => f.instances.flatMap((i) => statsOf(i, runtime[`${f.name}/${i.name}`]) ?? []));
  if (!stats.length) return null;
  const milli = stats.reduce((a, s) => a + s.cpuMillicores, 0);
  const mb = stats.reduce((a, s) => a + s.memoryMb, 0);
  return (
    <footer className="explorer-totals">
      <span>{stats.length} reporting</span>
      <span className="spacer" />
      <span>{milli.toFixed(0)} mcpu</span>
      <span>{mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${mb.toFixed(0)} MB`}</span>
    </footer>
  );
}

/** Drag a header onto a whole fleet. A filtered tree still orders the full list. */
function useFleetDrag(endpoint: string, fleets: Fleet[]) {
  const [over, setOver] = useState<{ name: string; side: "before" | "after" }>();
  const list = `fleets:${endpoint}`;
  const names = useMemo(() => fleets.map((f) => f.name), [fleets]);
  const end = (e: DragEvent) => {
    setOver(undefined);
    endDrag();
    // Scroll anchoring can leave the moved header outside the viewport.
    if (e.dataTransfer.dropEffect === "move") e.currentTarget.scrollIntoView({ block: "nearest" });
  };
  const target = (name: string) => {
    const source = (e: DragEvent) => {
      const d = dragged(e);
      if (d?.kind === "order" && d.list === list && d.name !== name && names.includes(d.name)) return d.name;
    };
    const hover = (e: DragEvent) => {
      const from = source(e);
      if (!from) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = "move";
      if (over?.name !== name) setOver({ name, side: names.indexOf(from) < names.indexOf(name) ? "after" : "before" });
    };
    return {
      "data-drop": over?.name === name ? over.side : undefined,
      onDragEnter: hover,
      onDragOver: hover,
      onDragLeave(e: DragEvent) {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver((prev) => prev?.name === name ? undefined : prev);
      },
      onDrop(e: DragEvent) {
        const from = source(e);
        if (!from) return;
        e.preventDefault();
        setOver(undefined);
        setPrefs({ fleetOrder: { ...ui().prefs.fleetOrder, [endpoint]: dropOn(names, from, name) } });
      },
    };
  };
  return { list, target, end };
}

function FleetRows({ fleet: f, open, selection, drag }: {
  fleet: Fleet;
  open: boolean;
  selection: Selection | undefined;
  drag?: ReturnType<typeof useFleetDrag>;
}) {
  const auto = usePref("automationMode")[f.name];
  const sel = selection?.kind === "fleet" && selection.fleet === f.name;
  // In its stead where its instances are not listed.
  const active = selection?.fleet === f.name && "instance" in selection && (!open || auto);
  const running = f.instances.filter(isRunning).length;
  return (
    <div className="tree-fleet" {...drag?.target(f.name)}>
      <div
        data-row={`f:${f.name}`}
        role="treeitem"
        aria-expanded={open}
        className={cx("tree-row fleet-row", sel && "is-selected", active && "is-active")}
        draggable={!!drag}
        onDragStart={(e) => drag && startDrag(e, { kind: "order", list: drag.list, name: f.name }, f.name)}
        onDragEnd={drag?.end}
        onClick={() => {
          select({ kind: "fleet", fleet: f.name });
          toggleFleet(f.name);
        }}
        onContextMenu={(e) => {
          select({ kind: "fleet", fleet: f.name });
          openMenu(e, fleetMenu(f));
        }}
      >
        <ChevronRight size={13} className={cx("chevron", open && "is-open")} />
        <span className="truncate" data-tip={drag && "Drag to reorder fleets"}>{f.name}</span>
        {!auto && <span className="faint fleet-count">{running ? `${running}/${f.instances.length}` : f.instances.length}</span>}
        <span className="spacer" />
        <span className="row-actions" onClick={(e) => e.stopPropagation()}>
          <IconButton size="sm" tip="Automation panel" icon={<Zap size={13} />} onClick={() => openAutomation(f.name)} />
          <IconButton size="sm" tip="Fleet settings (e)" icon={<Settings2 size={13} />} onClick={() => openFleet(f.name)} />
          <IconButton size="sm" tip={auto ? "Open the automation panel" : "New instance (a)"} icon={<Plus size={14} />} onClick={() => (auto ? openAutomation(f.name) : void newInstance(f.name))} />
        </span>
      </div>
      {open && (auto ? <AutomationRows fleet={f} selection={selection} /> : f.instances.map((i) => <InstanceRows key={i.name} fleet={f} i={i} selection={selection} />))}
      {open && !auto && f.instances.length === 0 && (
        <button type="button" className="tree-row tree-hint" onClick={() => void newInstance(f.name)}>
          <Plus size={13} /> New instance
        </button>
      )}
    </div>
  );
}

const same = (s: Selection | undefined, r: Ref) => s?.kind === "instance" && s.fleet === r.fleet && s.instance === r.instance;

function InstanceRows({ fleet, i, selection }: { fleet: Fleet; i: Instance; selection: Selection | undefined }) {
  const r: Ref = { fleet: fleet.name, instance: i.name };
  const key = refKey(r);
  const rt = useData((s) => s.runtime[key]);
  const layouts = useData((s) => s.state?.groupLayouts);
  const clusters = useData((s) => s.clusters);
  const job = useData((s) => s.jobs[key]);
  const forwards = useData((s) => s.forwards[key]);
  const remote = useData((s) => !!s.conn?.remote);
  const expanded = usePref("expanded")[key] && isRunning(i);
  const marked = useUI((s) => s.marked.includes(key));
  const active = useActiveKey() === key;
  const [drop, setDrop] = useState(false);
  const st = STATUS[i.status];
  const cluster = clusters?.find((c) => c.cluster?.id === i.kubeCluster);
  const { notes, unknown } = kubeNotes(i, rt, cluster, remote);
  const act = activity(i, rt, unknown);
  const groups = useMemo(() => (expanded ? sessionGroups(i.name, rt, savedLayouts({ groupLayouts: layouts ?? {} } as never, r)) : []), [expanded, rt, layouts, i.name, fleet.name]);
  const prs = prBadges(i, rt?.prStatus);
  const kube = i.backend === "BACKEND_TYPE_KUBERNETES";
  const branch = branchOf(i, rt);
  const step = job && ["INSTANCE_STATUS_CREATING", "INSTANCE_STATUS_CLONING", "INSTANCE_STATUS_REBUILDING"].includes(i.status) ? stepLabel(job.currentStep) : "";

  const click = (e: MouseEvent) => {
    if (e.ctrlKey || e.metaKey) {
      const sel = ui().selection;
      const shown = sel?.kind === "instance" && e.currentTarget.closest(".tree")?.querySelector(`[data-row="${CSS.escape(rowKey(sel))}"]`);
      const base = ui().marked.length ? ui().marked : shown ? [refKey(sel)] : [];
      useUI.setState({ marked: base.includes(key) ? base.filter((k) => k !== key) : [...base, key] });
      return;
    }
    select({ kind: "instance", ...r });
    if (ui().prefs.clickOpens) openInstance(r);
  };
  const accept = (e: DragEvent) => {
    const p = dragged(e);
    return (hasFiles(e) && isRunning(i)) || p?.kind === "color";
  };

  return (
    <>
      <div
        data-row={`i:${key}`}
        role="treeitem"
        aria-selected={same(selection, r)}
        className={cx("tree-row instance-row", same(selection, r) && "is-selected", active && "is-active", marked && "is-marked", drop && "is-drop", `is-${st.word}`)}
        draggable
        onDragStart={(e) => startDrag(e, { kind: "instance", refs: ui().marked.includes(key) ? ui().marked.map((k) => ({ fleet: k.slice(0, k.indexOf("/")), instance: k.slice(k.indexOf("/") + 1) })) : [r] }, key)}
        onDragEnd={endDrag}
        onDragOver={(e) => {
          if (!accept(e)) return;
          e.preventDefault();
          e.dataTransfer.dropEffect = "copy";
          setDrop(true);
        }}
        onDragLeave={() => setDrop(false)}
        onDrop={(e) => {
          setDrop(false);
          if (!accept(e)) return;
          e.preventDefault();
          void copyIn(r, [...e.dataTransfer.files].map((f) => pathOf(f, e.currentTarget.ownerDocument)).filter(Boolean));
        }}
        onClick={click}
        onDoubleClick={() => openInstance(r)}
        onAuxClick={(e) => e.button === 1 && openInstance(r)}
        onContextMenu={(e) => {
          if (!ui().marked.includes(key)) select({ kind: "instance", ...r });
          openMenu(e, instanceMenu(r));
        }}
      >
        <button
          type="button"
          className="tree-chevron"
          aria-label={expanded ? "Hide sessions" : "Show sessions"}
          disabled={!isRunning(i)}
          onClick={(e) => {
            e.stopPropagation();
            toggleInstanceRow(r);
          }}
        >
          {isRunning(i) && <ChevronRight size={13} className={cx("chevron", expanded && "is-open")} />}
        </button>
        <ActivityDot i={i} act={act} rt={rt} />
        <span className="instance-main">
          <span className="instance-line">
            <span className="truncate instance-name" style={{ color: colorVar(i.color) }}>{displayName(i)}</span>
            {i.automated && <span className="automated" data-tip={i.workflowRun ? "Made by a workflow run" : "Made by automation"}><Zap size={11} /></span>}
            <span className="spacer" />
            {forwards?.length ? <Badge tone="info" title={forwards.map((f) => f.label).join(", ")}><Network size={10} /> {forwards.length}</Badge> : null}
            {prs.length > 0 && (
              <span className="pr-tag">
                <PrBadges r={r} badges={prs} prs={rt?.prStatus?.prs ?? []} max={2} />
              </span>
            )}
            <StatusText i={i} act={act} rt={rt} />
          </span>
          <span className="instance-sub">
            <span className="truncate">
              {step ? `${step}…` : i.tag ? <span className="tag" onDoubleClick={(e) => (e.stopPropagation(), tagInstance(r))}># {i.tag}</span> : branch || targetLabel({ backend: i.backend, kubeCluster: i.kubeCluster ?? "" }, clusters)}
            </span>
            {notes.length > 0 && <span className="truncate note" data-tip={notes.join("\n")}>{notes.join(" · ")}</span>}
            <span className="spacer" />
            <span className={cx("backend", kube && clusters && (!cluster || (!usable(cluster.state) && cluster.state !== "KUBE_CLUSTER_STATE_CHECKING")) && "is-bad")} data-tip={targetLabel({ backend: i.backend, kubeCluster: i.kubeCluster ?? "" }, clusters) + (kube && clusters && !cluster ? " (missing)" : "") + (rt?.shareSync?.state === "SHARE_SYNC_STATE_SYNCING" ? " · syncing" : "")}>
              <BackendIcon backend={i.backend} size={12} />
              {kube && (branch || i.tag) && <span className="truncate">{clusterName(i.kubeCluster ?? "", clusters)}</span>}
            </span>
          </span>
        </span>
      </div>
      {expanded && (
        <>
          {groups.map((g) => (
            <SessionRow key={`${g.grouped}${g.id}`} r={r} g={g} rt={rt} selected={selection?.kind === "session" && same({ ...selection, kind: "instance" }, r) && selection.group === g.id} />
          ))}
          {rt?.desktops?.map((d) => (
            <DesktopRow key={d.id} r={r} d={d} selection={selection} />
          ))}
          <div
            data-row={`n:${key}`}
            className={cx("tree-row session-row tree-hint", selection?.kind === "new-session" && same({ ...selection, kind: "instance" }, r) && "is-selected")}
            onClick={() => {
              select({ kind: "new-session", ...r });
              newSession(r);
            }}
          >
            <Plus size={12} /> new session
          </div>
        </>
      )}
    </>
  );
}

export function ActivityDot({ i, act, rt }: { i: Instance; act: ReturnType<typeof activity>; rt: InstanceRuntime | undefined }) {
  if (isBusy(i)) return <Spinner size={12} />;
  if (act === "working") return <span className="agent-working" data-tip={`${toolName(rt?.agentTool)} is working`} />;
  if (act === "question") return <Hand className="question-mark" size={13} role="img" aria-label="Waiting for user" data-tip="Waiting for user" />;
  if (act === "waiting") return <Dot tone="warning" title={`${toolName(rt?.agentTool)} is waiting`} />;
  return <Dot tone={i.status === "INSTANCE_STATUS_FAILED" ? "danger" : isRunning(i) ? "success" : "neutral"} title={STATUS[i.status].word} />;
}

function StatusText({ i, act, rt }: { i: Instance; act: ReturnType<typeof activity>; rt: InstanceRuntime | undefined }) {
  const st = STATUS[i.status];
  if (!isRunning(i)) return <span className={cx("status-text", `tone-${st.tone}`)} data-tip={i.error || undefined}>{st.word}</span>;
  if (act === "working") return <span className="status-text tone-success">{toolName(rt?.agentTool)}</span>;
  if (act === "question") return <span className="status-text tone-question" data-tip="Waiting for user">Question</span>;
  if (act === "waiting") return <span className="status-text tone-warning">waiting</span>;
  if (act === "unknown") return <span className="status-text tone-neutral">agent ?</span>;
  return null;
}

function SessionRow({ r, g, rt, selected }: { r: Ref; g: SessionGroup; rt: InstanceRuntime | undefined; selected: boolean }) {
  const open = useUI((s) => !!s.openGroups[groupKey(r, g.id, g.grouped)]);
  const label = g.panes > 1 ? `${g.panes} panes` : g.tabs > 1 ? `${g.tabs} tabs` : "";
  return (
    <div
      data-row={`s:${refKey(r)}/${g.id}`}
      role="treeitem"
      className={cx("tree-row session-row", selected && "is-selected", g.dead && "is-dead", g.shipUrl && (shipped(g.shipUrl, rt?.prStatus) ? "is-shipped" : "is-ship"))}
      data-tip={g.dead ? "Saved, not running: opening it starts it again" : undefined}
      draggable
      onDragStart={(e) => startDrag(e, { kind: "session", ref: r, group: g.id, grouped: g.grouped }, g.id)}
      onDragEnd={endDrag}
      onClick={() => {
        select({ kind: "session", ...r, group: g.id });
        openSessionGroup(r, g);
      }}
      onContextMenu={(e) => {
        select({ kind: "session", ...r, group: g.id });
        openMenu(e, sessionMenu(r, g));
      }}
    >
      {open ? <Dot tone="success" /> : <TerminalSquare size={12} />}
      <span className="truncate">{g.id}</span>
      {g.shipUrl && <span aria-hidden>🚢</span>}
      {label && <span className="faint">{label}</span>}
      {g.attached && !open && <span className="faint" data-tip="Attached elsewhere">attached</span>}
    </div>
  );
}

function DesktopRow({ r, d, selection }: { r: Ref; d: DesktopSession; selection: Selection | undefined }) {
  const sel: Selection = { kind: "desktop", ...r, desktop: d.id };
  const selected = !!selection && rowKey(sel) === rowKey(selection);
  return (
    <div
      data-row={rowKey(sel)}
      role="treeitem"
      aria-selected={selected}
      className={cx("tree-row session-row", selected && "is-selected")}
      data-tip={`${d.name} · ${desktopLabel(d)}`}
      draggable
      onDragStart={(e) => startDrag(e, { kind: "desktop", ref: r, desktop: d.id }, d.name)}
      onDragEnd={endDrag}
      onClick={() => {
        select(sel);
        openDesktop(r, d);
      }}
      onContextMenu={(e) => {
        select(sel);
        openMenu(e, desktopMenu(r, d));
      }}
    >
      <Monitor size={12} />
      <span className="truncate">{d.name}</span>
      <span className="spacer" />
      <span className="faint truncate">{desktopLabel(d)}</span>
    </div>
  );
}

function AutomationRows({ fleet, selection }: { fleet: Fleet; selection: Selection | undefined }) {
  const status = useData((s) => s.automation);
  const collapsed = usePref("collapsedFleets");
  const s = fleet.settings;
  const lists = [
    { list: "triggers" as const, title: "Triggers", icon: <Zap size={12} />, items: s?.triggers ?? [] },
    { list: "agents" as const, title: "Agents", icon: <Bot size={12} />, items: s?.agents ?? [] },
    { list: "workflows" as const, title: "Workflows", icon: <Workflow size={12} />, items: s?.workflows ?? [] },
  ];
  return (
    <>
      {lists.map(({ list, title, icon, items }) => (
        <div key={list}>
          <div className="tree-label">
            <button type="button" aria-expanded={!collapsed[`${fleet.name}/${list}`]} onClick={() => setPrefs({ collapsedFleets: { ...collapsed, [`${fleet.name}/${list}`]: !collapsed[`${fleet.name}/${list}`] } })}>
              <ChevronRight size={11} className={cx("chevron", !collapsed[`${fleet.name}/${list}`] && "is-open")} /> {title} <span className="faint">{items.length}</span>
            </button>
            <span className="spacer" />
            <IconButton size="sm" tip="Add (a)" icon={<Plus size={12} />} onClick={() => editItem(fleet.name, list, "")} />
          </div>
          {!collapsed[`${fleet.name}/${list}`] && items.map((item) => {
            const sel: Selection = { kind: "automation", fleet: fleet.name, list, name: item.name };
            const on = selection && rowKey(selection) === rowKey(sel);
            const live = list === "agents" ? status.find((a) => a.fleet === fleet.name && a.agent === item.name)?.running ?? 0 : 0;
            return (
              <div
                key={item.name}
                data-row={rowKey(sel)}
                className={cx("tree-row session-row", on && "is-selected", "disabled" in item && item.disabled && "is-dead")}
                onClick={() => select(sel)}
                onDoubleClick={() => editItem(fleet.name, list, item.name)}
                onContextMenu={(e) => (select(sel), openMenu(e, itemMenu(fleet.name, list, item.name)))}
              >
                {icon}
                <span className="truncate">{item.name}</span>
                <span className="spacer" />
                {live > 0 && <Badge tone="success">{live} running</Badge>}
                {"disabled" in item && item.disabled && <Badge>paused</Badge>}
              </div>
            );
          })}
          {items.length === 0 && <button type="button" className="tree-row tree-hint" onClick={() => editItem(fleet.name, list, "")}><Plus size={12} /> none yet</button>}
        </div>
      ))}
    </>
  );
}

