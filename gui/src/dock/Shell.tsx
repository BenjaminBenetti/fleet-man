import { DockviewReact, type DockviewReadyEvent, type IDockviewHeaderActionsProps, type IDockviewPanelHeaderProps, type IWatermarkPanelProps } from "dockview-react";
import "dockview-react/dist/styles/dockview.css";
import { AppWindow, Bot, Boxes, Columns2, ExternalLink, Maximize2, Minimize2, Monitor, PanelBottom, Pencil, Plus, Puzzle, Rows2, SquareTerminal, X, type LucideIcon } from "lucide-react";
import { Activity as ActivityIcon, Code2, Eye, FileText, Folder, FolderOpen, Info, LayoutDashboard, Network, Play, Settings, Ship, Workflow, FolderTree } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { ComponentType } from "react";
import { openInstance } from "../actions/instances";
import { desktopsOf, openDesktop } from "../actions/desktops";
import { openItems } from "../actions/menus";
import { openGroup, openSessionGroup, groupsOf } from "../actions/sessions";
import { mac } from "../api/host";
import { commands } from "../commands";
import { createPane } from "../plugin/agent";
import { PaneIcon } from "../plugin/icon";
import { paneItems } from "../plugin/open";
import { colorVar, displayName, isRunning } from "../lib/instance";
import { follow, intended, trackPanels } from "./active";
import { Boundary } from "./Boundary";
import { tabText } from "./tabs";
import { currentInstance, useData, useInstance } from "../store/data";
import { flushPrefs, groupKey, renameTab, ui, useUI } from "../store/ui";
import { useCurrentThemeId, themeDocument } from "../theme/current";
import { detachPane, groupController } from "../term/group";
import { Button, cx, Dot, IconButton, Kbd } from "../ui/basic";
import { dragged, endDrag } from "../ui/dnd";
import { installTooltips, openMenu, prompt, type MenuItem } from "../ui/overlay";
import { dockApi, dockPanel, floatPanel, holdUnload, kindOf, popout, requestClose, restoreDock, setDockApi, storeDock, switchLayout, type OpenOptions, type PanelKind } from "./dock";
import { PANELS } from "./registry";
import { splitPane } from "../panels/group";

const ICONS: Record<PanelKind, LucideIcon> = {
  application: Boxes, files: FolderOpen, filePreview: Eye, desktop: Monitor,
  explorer: FolderTree, dashboard: LayoutDashboard, inspector: Info, activity: ActivityIcon, ports: Network, armada: Ship, settings: Settings, group: SquareTerminal, shell: SquareTerminal,
  local: SquareTerminal, logs: FileText, editor: Code2, triggerLogs: FileText, fleet: Folder, automation: Bot, workflow: Workflow, runs: Play, plugin: Puzzle,
};

const refOf = (p: Record<string, unknown> | undefined) => (p?.["instance"] && p["fleet"] ? { fleet: String(p["fleet"]), instance: String(p["instance"]) } : undefined);

async function renameTabAsk(id: string): Promise<void> {
  const p = dockApi()?.getPanel(id);
  if (!p) return;
  const ref = refOf(p.params as Record<string, unknown>);
  const inst = ref && currentInstance(ref);
  const name = await prompt({
    title: "Rename tab",
    label: "Name",
    value: ui().tabNames[id] ?? tabText(p.title ?? "", ref, inst ? displayName(inst) : ""),
    hint: "Not saved: the tab has its own name again when Fleet restarts. Leave it empty for that name now.",
    submit: "Rename",
    allowEmpty: true,
  });
  if (name !== undefined && dockApi()?.getPanel(id)) renameTab(id, name);
}

function tabMenu(id: string): MenuItem[] {
  const p = dockApi()?.getPanel(id);
  if (!p) return [];
  const where = p.api.location.type;
  const c = ctlOf(p.params as Record<string, unknown>, kindOf(p));
  return [
    { label: "Rename…", icon: <Pencil size={14} />, run: () => void renameTabAsk(id) },
    ...(id in ui().tabNames ? [{ label: "Reset name", run: () => renameTab(id, "") }] : []),
    { separator: true },
    ...(c
      ? [
          { label: "Split right", icon: <Columns2 size={14} />, run: () => c.focused && void splitPane(c, c.focused, "right") },
          { label: "Split down", icon: <Rows2 size={14} />, run: () => c.focused && void splitPane(c, c.focused, "bottom") },
          { separator: true },
        ]
      : []),
    { label: p.api.isMaximized() ? "Restore" : "Maximize", icon: <Maximize2 size={14} />, run: () => (p.api.isMaximized() ? p.api.exitMaximized() : p.api.maximize()), disabled: where !== "grid" },
    { label: "Move to a window", icon: <AppWindow size={14} />, run: () => void popout(p), disabled: where === "popout" },
    { label: "Float", icon: <PanelBottom size={14} />, run: () => floatPanel(p), disabled: where === "floating" },
    { label: "Dock", run: () => dockPanel(p), disabled: where === "grid" },
    { separator: true },
    { label: "Dock to", items: (["left", "right", "top", "bottom"] as const).map((d) => ({ label: `${d[0]!.toUpperCase()}${d.slice(1)} edge`, run: () => p.api.moveTo({ position: d }) })) },
    { separator: true },
    { label: "Close others here", run: () => [...p.group.panels].forEach((x) => x.id !== id && void requestClose(x.id)), disabled: p.group.panels.length < 2 },
    { label: "Close", icon: <X size={14} />, hint: "Ctrl+Shift+W", run: () => void requestClose(id) },
  ];
}

const keyOf = (p: Record<string, unknown>) => groupKey({ fleet: String(p["fleet"]), instance: String(p["instance"]) }, String(p["group"]), p["grouped"] !== false);

const ctlOf = (params: Record<string, unknown> | undefined, kind: PanelKind) => (kind === "group" && params ? groupController(keyOf(params)) : undefined);

function Tab({ api, params }: IDockviewPanelHeaderProps) {
  const kind = kindOf({ id: api.id });
  const Icon = ICONS[kind];
  const p = params as Record<string, string | undefined>;
  const ref = refOf(p);
  const inst = useInstance(ref);
  const act = useData((s) => (ref && isRunning(inst) ? s.runtime[`${ref.fleet}/${ref.instance}`]?.agentActivity : undefined));
  // The id stays the same on rename, including one from another client.
  const desktopName = useData((s) => kind === "desktop" && ref ? s.runtime[`${ref.fleet}/${ref.instance}`]?.desktops?.find((d) => d.id === p["desktop"])?.name : undefined);
  const [title, setTitle] = useState(api.title);
  useEffect(() => {
    // A panel can set its title on mount, before its tab subscribes.
    setTitle(api.title);
    const d = api.onDidTitleChange((e) => setTitle(e.title));
    return () => d.dispose();
  }, [api]);
  useEffect(() => {
    if (desktopName && ref) api.setTitle(`${desktopName} · ${ref.instance}`);
  }, [api, desktopName, ref?.instance]);
  const named = useUI((s) => s.tabNames[api.id]);
  // Titles name the instance; what it is called can change.
  const shown = named ?? tabText(title ?? "", ref, inst ? displayName(inst) : "");
  return (
    <div
      className="tab"
      data-tip={ref ? `${ref.fleet}/${ref.instance}` : kind === "files" || kind === "application" || kind === "explorer" ? shown : undefined}
      onAuxClick={(e) => e.button === 1 && void requestClose(api.id)}
      onContextMenu={(e) => openMenu(e, tabMenu(api.id))}
      onDoubleClick={() => kind !== "explorer" && kind !== "inspector" && (api.isMaximized() ? api.exitMaximized() : api.maximize())}
    >
      {kind === "plugin" ? <PaneIcon plugin={p["plugin"]!} pane={p["pane"]!} size={13} color={colorVar(inst?.color)} /> : <Icon size={13} style={{ color: colorVar(inst?.color) }} />}
      <span className="truncate">{shown}</span>
      {kind === "group" && act === "AGENT_ACTIVITY_WORKING" && <span className="agent-working" />}
      {kind === "group" && act === "AGENT_ACTIVITY_WAITING" && <Dot tone="warning" title="Waiting for you" />}
      <button type="button" className="tab-close" aria-label="Close" onMouseDown={(e) => e.stopPropagation()} onPointerDown={(e) => e.stopPropagation()} onClick={(e) => (e.stopPropagation(), void requestClose(api.id))}>
        <X size={12} />
      </button>
    </div>
  );
}

function GroupActions({ activePanel, api, group }: IDockviewHeaderActionsProps) {
  const [max, setMax] = useState(api.isMaximized());
  useEffect(() => {
    const d = dockApi()?.onDidMaximizedGroupChange(() => setMax(api.isMaximized()));
    return () => d?.dispose();
  }, [api]);
  const c = activePanel ? ctlOf(activePanel.params, kindOf(activePanel)) : undefined;
  const where = api.location.type;
  return (
    <div className="dock-actions">
      {c && (
        <>
          <IconButton size="sm" tip="Split right" icon={<Columns2 size={13} />} onClick={() => c.focused && void splitPane(c, c.focused, "right")} />
          <IconButton size="sm" tip="Split down" icon={<Rows2 size={13} />} onClick={() => c.focused && void splitPane(c, c.focused, "bottom")} />
        </>
      )}
      {where === "grid" && <IconButton size="sm" tip={max ? "Restore" : "Maximize"} icon={max ? <Minimize2 size={13} /> : <Maximize2 size={13} />} onClick={() => (max ? api.exitMaximized() : api.maximize())} />}
      {where !== "popout" && <IconButton size="sm" tip="Move to a window" icon={<ExternalLink size={13} />} onClick={() => void popout(group)} />}
      {where === "popout" && activePanel && <IconButton size="sm" tip="Back to the main window" icon={<PanelBottom size={13} />} onClick={() => dockPanel(activePanel)} />}
    </div>
  );
}

function AddTab({ group, activePanel }: IDockviewHeaderActionsProps) {
  const ref = useRef<HTMLSpanElement>(null);
  const active = activePanel?.id;
  useEffect(() => {
    const bar = ref.current?.closest(".dv-tabs-and-actions-container")?.querySelector<HTMLElement>(".dv-tabs-container");
    const win = bar?.ownerDocument.defaultView;
    if (!bar || !win) return;
    // The active tab stays in view, whatever room the bar has.
    const show = () => {
      const tab = bar.querySelector<HTMLElement>(":scope > .dv-active-tab");
      if (!tab) return;
      const end = tab.offsetLeft + tab.offsetWidth - bar.clientWidth;
      bar.scrollLeft = Math.min(tab.offsetLeft, Math.max(end, bar.scrollLeft));
    };
    const sized = new win.ResizeObserver(show);
    sized.observe(bar);
    const timer = setTimeout(show, 0);
    return () => {
      sized.disconnect();
      clearTimeout(timer);
    };
  }, [group, active]);
  return (
    <span ref={ref}>
      <IconButton size="sm" className="add-tab" tip="Open…" icon={<Plus size={14} />} onClick={(e) => openMenu(e.currentTarget, addMenu({ into: group.id }))} />
    </span>
  );
}

/** What a tab bar's + offers, all of it opening in that tab bar. */
function addMenu(at: OpenOptions): MenuItem[] {
  const fleets = Object.values(ui().prefsLoaded ? (useData.getState().state?.fleets ?? {}) : {}).sort((a, b) => (a.name < b.name ? -1 : 1));
  return [
    ...fleets.map((f) => ({ label: f.name, icon: <Folder size={14} />, items: openItems(f, at) })),
    { separator: true },
    ...commands().flatMap((c) => (c.panel ? { label: c.title, icon: c.icon, hint: c.keys, run: () => c.panel?.(at) } : [])),
    ...paneItems("app", at),
    { separator: true },
    { label: "Create pane…", icon: <Puzzle size={14} />, run: () => createPane() },
  ];
}

function Watermark(_: IWatermarkPanelProps) {
  return (
    <div className="watermark">
      <div className="logo-mark">fleet</div>
      <p className="muted">Open an instance from the explorer, or drag one here.</p>
      <p>
        <Kbd>{mac ? "⌘⇧P" : "Ctrl+Shift+P"}</Kbd> <span className="muted">command palette</span>
      </p>
      <Button onClick={() => void switchLayout("default")}>Restore the default layout</Button>
    </div>
  );
}

const components = Object.fromEntries(
  Object.entries(PANELS).map(([kind, panel]) => {
    const Panel = panel as ComponentType<object>;
    return [
      kind,
      (props: object) => (
        <Boundary>
          <Panel {...props} />
        </Boundary>
      ),
    ];
  }),
);

export function Dock() {
  const themeId = useCurrentThemeId();
  const onReady = (e: DockviewReadyEvent) => {
    setDockApi(e.api);
    restoreDock();
    let timer: ReturnType<typeof setTimeout> | undefined;
    e.api.onDidLayoutChange(() => {
      clearTimeout(timer);
      timer = setTimeout(storeDock, 600);
    });
    window.addEventListener("beforeunload", (ev) => {
      storeDock();
      void flushPrefs();
      holdUnload(ev);
    });
    e.api.onDidActivePanelChange((ev) => {
      const p = ev.panel;
      useUI.setState({ activePanel: p?.id });
      if (intended(p)) follow(p);
      const x = p?.params;
      if (p && kindOf(p) === "group" && x) useUI.setState({ activeGroup: keyOf(x) });
      else useUI.setState({ activeGroup: undefined });
    });
    // Fleet's own drags open panels where they end.
    e.api.onUnhandledDragOver((ev) => {
      const d = "dataTransfer" in ev.nativeEvent ? dragged(ev.nativeEvent) : undefined;
      if (d?.kind === "instance" || d?.kind === "session" || d?.kind === "desktop" || d?.kind === "pane") ev.accept();
    });
    e.api.onDidDrop((ev) => {
      const d = "dataTransfer" in ev.nativeEvent ? dragged(ev.nativeEvent) : undefined;
      endDrag();
      if (!d) return;
      const direction = ({ left: "left", right: "right", top: "above", bottom: "below", center: "within" } as const)[ev.position];
      const at = ev.group ? { into: ev.group.id, direction } : {};
      if (d.kind === "instance") d.refs.forEach((r) => openInstance(r, at));
      if (d.kind === "session") {
        const g = groupsOf(d.ref).find((x) => x.id === d.group && x.grouped === d.grouped);
        if (g) openSessionGroup(d.ref, g, at);
      }
      if (d.kind === "desktop") {
        const desktop = desktopsOf(d.ref).find((x) => x.id === d.desktop);
        if (desktop) openDesktop(d.ref, desktop, at);
      }
      if (d.kind === "pane") {
        void detachPane(d.ref, d.session, d.key).then((gid) => gid && openGroup(d.ref, gid, true, at));
      }
    });
    e.api.onDidAddPopoutGroup((g) => dressWindow(g.window));
  };
  return (
    <DockviewReact
      className={cx("dock", `dock-${themeId}`)}
      components={components as never}
      tabComponents={{ tab: Tab as never }}
      defaultTabComponent={Tab as never}
      rightHeaderActionsComponent={GroupActions}
      leftHeaderActionsComponent={AddTab}
      watermarkComponent={Watermark}
      onReady={onReady}
      popoutUrl="popout.html"
      dndStrategy="html5"
      theme={{ name: "fleet", className: "dockview-theme-fleet", gap: 6 }}
      floatingGroupBounds="boundedWithinViewport"
      scrollbars="native"
    />
  );
}

const dressed = new WeakSet<Window>();

/** Gives a popped out window the theme, tooltips and keys of the main one. */
function dressWindow(win: Window): void {
  if (dressed.has(win)) return;
  dressed.add(win);
  const doc = win.document;
  themeDocument(doc);
  installTooltips(doc);
  doc.body.classList.add("popout");
  trackWindow(win);
}

let onKey: ((e: KeyboardEvent) => void) | undefined;
export function setWindowKeys(fn: (e: KeyboardEvent) => void): void {
  onKey = fn;
}

export function trackWindow(win: Window): void {
  win.addEventListener("focus", () => useUI.setState({ activeDoc: win.document }));
  win.addEventListener("pointerdown", () => useUI.setState({ activeDoc: win.document }), true);
  win.addEventListener("keydown", () => ui().activeDoc !== win.document && useUI.setState({ activeDoc: win.document }), true);
  win.addEventListener("keydown", (e) => onKey?.(e), true);
  trackPanels(win);
  win.addEventListener("pagehide", () => useUI.setState({ activeDoc: document }));
  // A file dropped beside a target must not replace the page.
  for (const type of ["dragover", "drop"] as const) win.addEventListener(type, (e) => e.dataTransfer?.types.includes("Files") && e.preventDefault());
}

