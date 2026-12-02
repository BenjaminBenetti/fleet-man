// An open session group: its panes, their terminals and its saved layout. It
// lives outside of React, so that a panel can move between windows without its
// terminals noticing.
import { bridge, errorText } from "../api/client";
import { dropLayout, liveSessions, markFresh, onCreated, savedLayout, sessionsFor, writeLayout } from "../actions/sessions";
import type { Ref } from "../lib/instance";
import { paneSession, randomHex, rootSession } from "../lib/sessions";
import { fromLayout, insertBeside, leaf, leaves, removeLeaf, sameTree, setWeights, swapLeaves, toLayout, type Side, type Tree } from "../lib/splitTree";
import { useData } from "../store/data";
import { attempt, groupKey, notify, ui, useUI } from "../store/ui";
import { confirm } from "../ui/overlay";
import { FleetTerminal, type TermState } from "./terminal";

const open = new Map<string, GroupController>();

export function groupController(key: string): GroupController | undefined {
  return open.get(key);
}

export const openControllers = () => [...open.values()];

export class GroupController {
  tree: Tree;
  zoomed?: string;
  focused?: string;
  readonly terminals = new Map<string, FleetTerminal>();
  readonly states = new Map<string, TermState>();
  readonly titles = new Map<string, string>();
  private listeners = new Set<() => void>();
  private version = 0;
  private dirty = false;
  private saveTimer?: ReturnType<typeof setTimeout>;
  /** Sessions this view let go of, for a while; those that end or move away
   * are missing from the saved layout before the runtime drops them. */
  private released = new Map<string, { until: number; gone: boolean }>();
  private unsubscribe: () => void;
  private seen = new Set<string>();
  disposed = false;

  constructor(
    readonly ref: Ref,
    readonly group: string,
    readonly grouped: boolean,
    private readonly panelId: string,
    private readonly closePanel: () => void,
  ) {
    const sessions = sessionsFor(ref, group, grouped);
    this.tree = this.restore(sessions);
    this.focused = leaves(this.tree)[0];
    for (const s of this.live()) this.seen.add(s);
    // What is open is what comes back: also a group that was never split.
    const saved = grouped ? savedLayout(ref, group) : undefined;
    if (grouped && (saved?.sessions.length !== sessions.length || !saved.sessions.every((s) => sessions.includes(s)))) this.touch();
    open.set(this.key, this);
    useUI.setState((s) => ({ openGroups: { ...s.openGroups, [this.key]: panelId } }));
    const offRuntime = useData.subscribe((s, prev) => {
      if (s.runtime !== prev.runtime) this.onRuntime();
    });
    const offCreated = onCreated((r, gid, sessions, layout) => {
      if (this.grouped && r.fleet === ref.fleet && r.instance === ref.instance && gid === group) this.takeOn(sessions, layout);
    });
    this.unsubscribe = () => {
      offRuntime();
      offCreated();
    };
  }

  /** Takes on the group made anew under this one's name while it was open: its
   * panes, whose sessions ended, give way to the new ones, laid out as made. */
  private takeOn(sessions: string[], layout: string): void {
    if (this.disposed) return;
    // Every pane attaches anew: one of the same name as before is another
    // session, which the ended one's terminal is not attached to.
    for (const t of this.terminals.values()) t.dispose();
    this.terminals.clear();
    this.states.clear();
    this.tree = fromLayout(layout, sessions);
    this.zoomed = undefined;
    this.focused = leaves(this.tree)[0];
    for (const s of sessions) this.seen.add(s);
    this.changed();
    if (this.focused) this.focusLater(this.focused);
  }

  get key(): string {
    return groupKey(this.ref, this.group, this.grouped);
  }

  // ---- what React reads ------------------------------------------------------------

  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };

  snapshot = (): number => this.version;

  private changed(): void {
    this.version++;
    for (const fn of this.listeners) fn();
  }

  // ---- panes -----------------------------------------------------------------------

  private restore(sessions: string[]): Tree {
    const saved = this.grouped ? savedLayout(this.ref, this.group) : undefined;
    if (!saved || saved.sessions.length === 0) return fromLayout("", sessions);
    // The saved view, less what ended since, with what was added since below.
    let tree: Tree | undefined = fromLayout(saved.layout, saved.sessions);
    for (const s of saved.sessions) if (!sessions.includes(s)) tree = tree && removeLeaf(tree, s);
    for (const s of sessions) {
      if (saved.sessions.includes(s)) continue;
      const last: string | undefined = tree && leaves(tree).pop();
      tree = tree && last ? insertBeside(tree, last, "bottom", leaf(s)) : leaf(s);
    }
    return tree ?? fromLayout("", sessions);
  }

  terminal(session: string): FleetTerminal {
    let t = this.terminals.get(session);
    if (t) return t;
    t = new FleetTerminal({ method: "pty.attach", params: { ...this.ref, session } });
    this.terminals.set(session, t);
    t.onState = (s) => {
      this.states.set(session, s);
      if (s.state === "exited" && s.exit.code === 0) this.ended(session);
      else this.changed();
    };
    t.onFocus = () => this.focus(session, false);
    t.onTitle = (title) => {
      this.titles.set(session, title);
      this.changed();
    };
    return t;
  }

  focus(session: string, move = true): void {
    if (this.focused !== session) {
      this.focused = session;
      if (this.zoomed) this.zoomed = session;
      this.changed();
    }
    useUI.setState({ activeGroup: this.key });
    if (move) this.terminals.get(session)?.focus();
  }

  /** Puts the focus in a pane once it is drawn, if its panel is the active one:
   * a panel the user is not in does not take the focus. */
  private focusLater(session: string): void {
    setTimeout(() => {
      if (!this.disposed && ui().activePanel === this.panelId) this.terminals.get(session)?.focus();
    }, 30);
  }

  focusNext(step: 1 | -1): void {
    const all = toLayout(this.tree).sessions;
    const at = all.indexOf(this.focused ?? "");
    this.focus(all[(at + step + all.length) % all.length]!);
  }

  /** Splits a pane. A session of its own cannot be: it has no group. */
  split(session: string, side: Side): string | undefined {
    if (!this.grouped) return undefined;
    const added = paneSession(this.ref.instance, this.group);
    this.tree = insertBeside(this.tree, session, side, leaf(added));
    this.zoomed = undefined;
    this.focused = added;
    this.touch();
    this.changed();
    this.focusLater(added);
    return added;
  }

  move(session: string, target: string, zone: Side | "center"): void {
    if (session === target) return;
    if (zone === "center") this.tree = swapLeaves(this.tree, session, target);
    else {
      const rest = removeLeaf(this.tree, session);
      if (!rest) return;
      this.tree = insertBeside(rest, target, zone, leaf(session));
    }
    this.touch();
    this.changed();
  }

  /** Takes a session of another group of the instance into this one. */
  async adopt(session: string, from: string | undefined, target: string, zone: Side | "center"): Promise<void> {
    if (!this.grouped) return notify("warning", "Only a grouped session can have panes");
    const name = paneSession(this.ref.instance, this.group);
    this.seen.add(name); // not one that another client added
    await attempt(async () => {
      markFresh(this.ref, this.group);
      await bridge().call("session.move", { ...this.ref, from: session, to: name });
      if (from) groupController(from)?.release(session, true);
      this.tree = insertBeside(this.tree, target, zone === "center" ? "bottom" : zone, leaf(name));
      this.focused = name;
      this.touch();
      this.changed();
    }, "Could not move the session: ");
  }

  setTree(t: Tree): void {
    this.tree = t;
    this.changed();
  }

  /** Every pane as wide, or as high, as its neighbours. */
  balance(): void {
    const even = (t: Tree): Tree => (t.kind === "leaf" ? t : { ...t, children: t.children.map(even), weights: t.children.map(() => 1 / t.children.length) });
    this.tree = even(setWeights(this.tree, [], []));
    this.touch();
    this.changed();
  }

  zoom(session: string): void {
    this.zoomed = this.zoomed === session ? undefined : session;
    this.focused = session;
    this.changed();
    this.focusLater(session);
  }

  /** Drops a pane from the view. Its session runs on until the next open, or
   * has moved to another group. */
  release(session: string, gone = false): void {
    this.released.set(session, { until: Date.now() + 5000, gone });
    this.drop(session);
  }

  async kill(session: string): Promise<void> {
    if (leaves(this.tree).length === 1 && !(await confirm({ title: "End session", body: `Remove session ${this.group} from ${this.ref.fleet}/${this.ref.instance}?`, confirm: "End", danger: true }))) return;
    this.released.set(session, { until: Date.now() + 10000, gone: true });
    const last = leaves(this.tree).length === 1;
    await attempt(() => bridge().call("session.kill", { ...this.ref, session }), "Failed to delete session: ");
    this.drop(session);
    if (last && this.grouped) void dropLayout(this.ref, this.group).catch(() => undefined);
  }

  private ended(session: string): void {
    if (this.disposed || !leaves(this.tree).includes(session)) return;
    this.released.set(session, { until: Date.now() + 5000, gone: true });
    this.drop(session);
  }

  private drop(session: string): void {
    this.terminals.get(session)?.dispose();
    this.terminals.delete(session);
    this.states.delete(session);
    const t = removeLeaf(this.tree, session);
    if (!t) {
      this.closePanel();
      return;
    }
    if (this.zoomed === session) this.zoomed = undefined;
    this.tree = t;
    if (this.focused === session) {
      this.focused = leaves(t)[0];
      if (this.focused) this.focusLater(this.focused);
    }
    this.touch();
    this.changed();
  }

  /** Moves the terminals into the panel's current document. */
  remount(): void {
    for (const t of this.terminals.values()) {
      const at = t.element.parentElement;
      if (at) t.mount(at);
    }
  }

  // ---- the saved layout --------------------------------------------------------------

  /** Marks a change of the user's; it is saved once the daemon sees it too. */
  touch(): void {
    if (!this.grouped) return;
    this.dirty = true;
    clearTimeout(this.saveTimer);
    this.saveTimer = setTimeout(() => void this.save(), 350);
  }

  private live(): string[] {
    return liveSessions(this.ref, this.group, this.grouped);
  }

  private async save(): Promise<void> {
    if (!this.dirty || this.disposed) return;
    const panes = new Set(leaves(this.tree));
    const live = this.live().filter((s) => !this.released.get(s)?.gone);
    if (live.length !== panes.size || !live.every((s) => panes.has(s))) return; // The runtime lags: onRuntime tries again.
    const { layout, sessions } = toLayout(this.tree);
    const saved = savedLayout(this.ref, this.group);
    this.dirty = false;
    if (saved && saved.sessions.length === sessions.length && saved.sessions.every((s, i) => s === sessions[i]) && sameTree(fromLayout(saved.layout, saved.sessions), this.tree)) return;
    await writeLayout(this.ref, this.group, sessions, layout).catch((e: unknown) => notify("warning", `Could not save the layout: ${errorText(e)}`));
  }

  private onRuntime(): void {
    const live = this.live();
    const now = Date.now();
    for (const [s, r] of this.released) if (!live.includes(s) || now > r.until) this.released.delete(s);
    const panes = leaves(this.tree);
    for (const s of live) {
      if (this.seen.has(s) || panes.includes(s) || this.released.has(s)) continue;
      // A pane another client added to this group.
      const last = panes[panes.length - 1];
      if (this.grouped && last) {
        this.tree = insertBeside(this.tree, last, "bottom", leaf(s));
        this.dirty = true;
        this.changed();
      }
    }
    for (const s of live) this.seen.add(s);
    for (const s of [...this.seen]) if (!live.includes(s)) this.seen.delete(s);
    if (this.dirty) this.touch();
  }

  dispose(): void {
    if (this.disposed) return;
    void this.flush();
    this.disposed = true;
    clearTimeout(this.saveTimer);
    this.unsubscribe();
    for (const t of this.terminals.values()) t.dispose();
    this.terminals.clear();
    if (open.get(this.key) === this) open.delete(this.key);
    useUI.setState((s) => {
      const { [this.key]: was, ...rest } = s.openGroups;
      return { openGroups: was === this.panelId ? rest : s.openGroups, activeGroup: s.activeGroup === this.key ? undefined : s.activeGroup };
    });
  }

  flush(): Promise<void> {
    clearTimeout(this.saveTimer);
    return this.save();
  }
}

/** A new group's root session, for a pane dragged out on its own. */
export async function detachPane(ref: Ref, session: string, fromKey: string): Promise<string | undefined> {
  const gid = randomHex(3);
  return attempt(async () => {
    markFresh(ref, gid);
    await bridge().call("session.move", { ...ref, from: session, to: rootSession(ref.instance, gid) });
    groupController(fromKey)?.release(session, true);
    return gid;
  }, "Could not move the session: ");
}
