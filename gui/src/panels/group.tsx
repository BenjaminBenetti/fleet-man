import { AppWindow, Columns2, Copy, Maximize2, Minimize2, MoreHorizontal, RotateCw, Rows2, Search, SquareTerminal, Trash2, X } from "lucide-react";
import type { IDockviewPanelProps } from "dockview-react";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { DragEvent } from "react";
import { errorText } from "../api/client";
import { newSession, showLogs } from "../actions/instances";
import { openGroup, createSession, liveSessions, onCreated } from "../actions/sessions";
import { dockApi, opened, popout } from "../dock/dock";
import { displayName, isRunning, STATUS, type Ref } from "../lib/instance";
import { leaves } from "../lib/splitTree";
import { useData, useInstance } from "../store/data";
import { attempt, ui } from "../store/ui";
import { ensureTmux, hasTmux } from "../term/tmux";
import { detachPane, GroupController } from "../term/group";
import { attachFiles, pathsOf } from "../term/attach";
import type { FleetTerminal, TermState } from "../term/terminal";
import { Button, cx, Empty, IconButton, Input, Spinner } from "../ui/basic";
import { dragged, endDrag, hasFiles, startDrag, type Zone } from "../ui/dnd";
import { Loading, openMenu, type MenuItem } from "../ui/overlay";
import { SplitView } from "../ui/SplitView";

type Params = Ref & { group: string; grouped: boolean };

export function GroupPanel({ params, api }: IDockviewPanelProps<Params>) {
  const ref: Ref = { fleet: params.fleet, instance: params.instance };
  const [ctl, setCtl] = useState<GroupController>();
  const inst = useInstance(ref);

  // Only what the daemon lists now can tell which of its sessions are left.
  const known = useData((s) => !!s.state && !!s.runtime[`${params.fleet}/${params.instance}`]);
  const [late, setLate] = useState(false);
  const ready = !!inst && isRunning(inst) && (known || late);
  useEffect(() => {
    const t = setTimeout(() => setLate(true), 8000);
    return () => clearTimeout(t);
  }, []);
  // A group that a layout brought back is not created anew without asking;
  // it comes back when its sessions do, or one is made under its name here.
  const [again, setAgain] = useState(() => opened.has(api.id));
  const alive = useData(() => liveSessions(ref, params.group, params.grouped).length > 0);
  useEffect(
    () => onCreated((r, gid) => r.fleet === params.fleet && r.instance === params.instance && gid === params.group && params.grouped && setAgain(true)),
    [params.fleet, params.instance, params.group, params.grouped],
  );
  const gone = ready && !ctl && !again && !alive;
  // tmux first, so that the panes do not each try to install it.
  const tmux = useTmux(ref, ready && !gone, inst?.containerId);
  const start = ready && !gone && tmux.state === "ok";
  useEffect(() => {
    if (!start) return;
    const c = new GroupController(ref, params.group, params.grouped, api.id, () => api.close());
    setCtl(c);
    return () => {
      c.dispose();
      setCtl(undefined);
    };
  }, [params.fleet, params.instance, params.group, params.grouped, start]);

  useEffect(() => {
    if (!ctl) return;
    // The focus goes in later, if the panel is still the active one: another
    // panel may have been activated meanwhile, and taking the focus from it
    // would activate this one again, and that one in turn.
    const refocus = () => api.isActive && ctl.focused && ctl.focus(ctl.focused);
    const moved = () =>
      setTimeout(() => {
        ctl.remount();
        refocus();
      }, 60);
    const subs = [
      api.onDidActiveChange((e) => e.isActive && setTimeout(refocus, 0)),
      api.onDidLocationChange(moved),
      api.onDidGroupChange(moved),
      api.onDidVisibilityChange((e) => e.isVisible && setTimeout(() => ctl.terminals.forEach((t) => t.refit()), 0)),
    ];
    if (api.isActive) setTimeout(refocus, 60);
    return () => subs.forEach((s) => s.dispose());
  }, [ctl, api]);

  if (gone) {
    return (
      <Empty icon={<SquareTerminal size={20} />} title={`${params.group} has ended`} actions={<><Button onClick={() => api.close()}>Close</Button><Button variant="primary" onClick={() => setAgain(true)}>Start it again</Button></>}>
        Its sessions ended while this panel was closed.
      </Empty>
    );
  }
  if (!ctl) {
    if (inst && isRunning(inst) && tmux.state === "failed") {
      return (
        <Empty icon={<SquareTerminal size={20} />} title="tmux could not be installed" actions={<><Button onClick={() => api.close()}>Close</Button><Button variant="primary" onClick={tmux.retry}>Try again</Button></>}>
          <span className="selectable">{tmux.error}</span>
        </Empty>
      );
    }
    if (inst && isRunning(inst) && tmux.state === "installing") return <Loading what={`Installing tmux in ${displayName(inst)}…`} />;
    if (!inst || isRunning(inst)) return <Loading what="Looking for its sessions…" />;
    return (
      <div className="empty">
        <h3>{displayName(inst)} is {STATUS[inst.status].word}</h3>
        <p>Its sessions come back when it runs.</p>
      </div>
    );
  }
  return <GroupView ctl={ctl} panel={api} />;
}

type TmuxState = { state: "checking" | "installing" | "ok" } | { state: "failed"; error: string };

/** Whether tmux runs in the instance, installing it when it is missing. */
function useTmux(ref: Ref, wanted: boolean, container: string | undefined): TmuxState & { retry: () => void } {
  const [s, setS] = useState<TmuxState>(() => ({ state: hasTmux(ref) ? "ok" : "checking" }));
  const [tries, setTries] = useState(0);
  useEffect(() => {
    if (!wanted) return;
    if (hasTmux(ref)) return setS({ state: "ok" });
    let alive = true;
    setS({ state: "checking" });
    ensureTmux(ref, () => alive && setS({ state: "installing" })).then(
      () => alive && setS({ state: "ok" }),
      (e: unknown) => alive && setS({ state: "failed", error: errorText(e) }),
    );
    return () => {
      alive = false;
    };
  }, [wanted, ref.fleet, ref.instance, container, tries]);
  return { ...s, retry: () => setTries((n) => n + 1) };
}

function GroupView({ ctl, panel }: { ctl: GroupController; panel: IDockviewPanelProps<Params>["api"] }) {
  useSyncExternalStore(ctl.subscribe, ctl.snapshot);
  const accept = (e: DragEvent, session: string): boolean | "center" => {
    const p = dragged(e);
    if (p?.kind !== "pane") return false;
    if (p.ref.fleet !== ctl.ref.fleet || p.ref.instance !== ctl.ref.instance) return false;
    return p.key === ctl.key ? p.session !== session : ctl.grouped;
  };
  const drop = (e: DragEvent, session: string, zone: Zone) => {
    const p = dragged(e);
    endDrag();
    if (p?.kind !== "pane") return;
    if (p.key === ctl.key) ctl.move(p.session, session, zone);
    else void ctl.adopt(p.session, p.key, session, zone);
  };
  const many = leaves(ctl.tree).length > 1;
  return (
    <SplitView
      className="group-view"
      tree={ctl.tree}
      zoomed={ctl.zoomed}
      onTree={(t) => ctl.setTree(t)}
      onCommit={() => ctl.touch()}
      accept={accept}
      onDropPane={drop}
      pane={(p) => <Pane ctl={ctl} session={p.session} many={many} panel={panel} />}
    />
  );
}

export async function splitPane(ctl: GroupController, session: string, side: "right" | "bottom"): Promise<void> {
  if (ctl.split(session, side)) return;
  // A session of its own has no group: the split is a new session beside it.
  const gid = await attempt(() => createSession(ctl.ref, ""), "Failed to create session: ");
  if (gid) openGroup(ctl.ref, gid, true, { beside: ui().openGroups[ctl.key], direction: side === "right" ? "right" : "below" });
}

function Pane({ ctl, session, many, panel }: { ctl: GroupController; session: string; many: boolean; panel: IDockviewPanelProps<Params>["api"] }) {
  const t = ctl.terminal(session);
  const state = ctl.states.get(session) ?? t.state;
  const [find, setFind] = useState(false);
  const focused = ctl.focused === session;
  const zoomed = ctl.zoomed === session;
  const index = leaves(ctl.tree).indexOf(session) + 1;

  useEffect(() => {
    findHooks.set(t, () => setFind(true));
    return () => void findHooks.delete(t);
  }, [t]);

  const menu = (): MenuItem[] => [
    { label: "Split right", icon: <Columns2 size={14} />, hint: "Ctrl+Shift+D", run: () => void splitPane(ctl, session, "right") },
    { label: "Split down", icon: <Rows2 size={14} />, hint: "Ctrl+Shift+E", run: () => void splitPane(ctl, session, "bottom") },
    ...(many
      ? [
          { label: zoomed ? "Restore panes" : "Zoom pane", icon: <Maximize2 size={14} />, hint: "Ctrl+Shift+Enter", run: () => ctl.zoom(session) },
          { label: "Balance panes", run: () => ctl.balance() },
          { label: "Move to a session of its own", run: () => void detachPane(ctl.ref, session, ctl.key).then((gid) => gid && openGroup(ctl.ref, gid, true)) },
          { label: "Hide pane (its session runs on)", run: () => ctl.release(session) },
        ]
      : []),
    { separator: true },
    { label: "New tab (tmux window)", hint: "Ctrl+X c", run: () => t.send("\x18c") },
    { label: "Find…", icon: <Search size={14} />, hint: "Ctrl+Shift+F", run: () => setFind(true) },
    { label: "Copy", icon: <Copy size={14} />, hint: "Ctrl+Shift+C", disabled: !t.term.hasSelection(), run: () => void t.copy() },
    { label: "Paste", hint: "Ctrl+Shift+V", run: () => void t.pasteClipboard() },
    { label: "Reattach", icon: <RotateCw size={14} />, run: () => t.reconnect() },
    { separator: true },
    { label: "New session…", run: () => newSession(ctl.ref) },
    { label: "Open in a window", icon: <AppWindow size={14} />, run: () => void popoutPanel(panel) },
    { label: "Logs", run: () => showLogs(ctl.ref) },
    { separator: true },
    { label: many ? "End this pane's session" : "End session", icon: <Trash2 size={14} />, danger: true, run: () => void ctl.kill(session) },
  ];

  return (
    <div className={cx("pane", focused && many && "is-focused", !many && "is-only")}>
      {(many || find) && (
        <header
          className="pane-head"
          draggable={many}
          onDragStart={(e) => startDrag(e, { kind: "pane", ref: ctl.ref, key: ctl.key, session })}
          onDragEnd={endDrag}
          onDoubleClick={() => many && ctl.zoom(session)}
          onMouseDown={() => ctl.focus(session)}
          onContextMenu={(e) => openMenu(e, menu())}
        >
          <span className="pane-no">{index}</span>
          {find ? <FindBar t={t} onClose={() => (setFind(false), t.focus())} /> : <span className="truncate muted">{ctl.titles.get(session) || session.split("~").slice(2).join("~") || ctl.group}</span>}
          <span className="spacer" />
          <span className="pane-actions">
            <IconButton size="sm" tip="Split right" icon={<Columns2 size={12} />} onClick={() => void splitPane(ctl, session, "right")} />
            <IconButton size="sm" tip="Split down" icon={<Rows2 size={12} />} onClick={() => void splitPane(ctl, session, "bottom")} />
            {many && <IconButton size="sm" tip={zoomed ? "Restore panes" : "Zoom"} icon={zoomed ? <Minimize2 size={12} /> : <Maximize2 size={12} />} onClick={() => ctl.zoom(session)} />}
            <IconButton size="sm" tip="More" icon={<MoreHorizontal size={13} />} onClick={(e) => openMenu(e.currentTarget, menu())} />
            <IconButton size="sm" variant="danger" tip="End this pane's session" icon={<X size={13} />} onClick={() => void ctl.kill(session)} />
          </span>
        </header>
      )}
      <TermHost t={t} onMenu={menu} />
      <PaneOverlay state={state} t={t} onClose={() => ctl.release(session)} />
    </div>
  );
}

const findHooks = new Map<FleetTerminal, () => void>();
export const openFind = (t: FleetTerminal) => findHooks.get(t)?.();

async function popoutPanel(panel: IDockviewPanelProps["api"]): Promise<void> {
  const p = dockApi()?.getPanel(panel.id);
  if (p) await popout(p);
}

export function TermHost({ t, onMenu }: { t: FleetTerminal; onMenu?: () => MenuItem[] }) {
  const host = useRef<HTMLDivElement>(null);
  const [over, setOver] = useState(false);
  useEffect(() => {
    const el = host.current;
    if (el) t.mount(el);
  }, [t]);
  return (
    <div
      ref={host}
      className={cx("term-host", over && "is-over")}
      onDragOver={(e) => {
        if (!hasFiles(e)) return;
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = "copy";
        setOver(true);
      }}
      onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as Node | null) && setOver(false)}
      onDrop={(e) => {
        setOver(false);
        if (!hasFiles(e)) return;
        e.preventDefault();
        e.stopPropagation();
        t.focus();
        void attachFiles(t, pathsOf([...e.dataTransfer.files], e.currentTarget.ownerDocument));
      }}
      onContextMenu={(e) => {
        // The program has the mouse unless shift is held.
        if (t.term.modes.mouseTrackingMode !== "none" && !e.shiftKey) return e.preventDefault();
        if (onMenu) openMenu(e, onMenu());
      }}
    />
  );
}

export function PaneOverlay({ state, t, onClose, closeLabel = "Close pane" }: { state: TermState; t: FleetTerminal; onClose: () => void; closeLabel?: string }) {
  if (state.state === "connecting") {
    return (
      <div className="pane-note">
        <Spinner /> Connecting…
      </div>
    );
  }
  if (state.state === "running" || (state.state === "exited" && state.exit.code === 0)) return null;
  return (
    <div className="pane-over">
      <div className="card">
        <div className="card-body">
          <h3>{state.state === "lost" ? "Connection lost" : state.exit.error ? "Could not attach" : `exited with code ${state.exit.code}`}</h3>
          <p className="muted selectable">{state.state === "lost" ? state.reason : state.exit.error}</p>
          <div className="row">
            <Button variant="primary" size="sm" icon={<RotateCw size={13} />} onClick={() => t.reconnect()}>Reconnect</Button>
            <Button size="sm" onClick={onClose}>{closeLabel}</Button>
          </div>
        </div>
      </div>
    </div>
  );
}

export function FindBar({ t, onClose }: { t: FleetTerminal; onClose: () => void }) {
  const [q, setQ] = useState("");
  const go = (back: boolean) => (back ? t.search.findPrevious(q) : t.search.findNext(q));
  return (
    <span className="find">
      <Input
        autoFocus
        placeholder="Find"
        value={q}
        onValue={(v) => {
          setQ(v);
          t.search.findNext(v, { incremental: true });
        }}
        onKeyDown={(e) => {
          e.stopPropagation();
          if (e.key === "Enter") go(e.shiftKey);
          if (e.key === "Escape") onClose();
        }}
      />
    </span>
  );
}
