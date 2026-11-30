// tmux session naming, shared with the TUI (internal/tui/groups.go): a session
// is `<instance>~<group>` (a group's root pane) or `<instance>~<group>~<hex>`
// (its other panes). Anything else is a session of its own.
import type { GroupLayout, InstanceRuntime, TmuxSession } from "../api/proto.gen";

export function sanitize(name: string): string {
  return name.replace(/[.:/]/g, "-") || "fleet";
}

export function randomHex(bytes: number): string {
  const b = crypto.getRandomValues(new Uint8Array(bytes));
  return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

export const rootSession = (instance: string, gid: string) => `${sanitize(instance)}~${gid}`;
export const paneSession = (instance: string, gid: string) => `${sanitize(instance)}~${gid}~${randomHex(2)}`;

/** The group a session belongs to; undefined for a session on its own. */
export function groupOf(instance: string, session: string): string | undefined {
  const prefix = sanitize(instance) + "~";
  if (!session.startsWith(prefix)) return undefined;
  const rest = session.slice(prefix.length);
  const at = rest.indexOf("~");
  const gid = at < 0 ? rest : rest.slice(0, at);
  return gid || undefined;
}

export function inGroup(instance: string, session: string, gid: string): boolean {
  const root = rootSession(instance, gid);
  return session === root || session.startsWith(root + "~");
}

/** A row of an instance's session list. */
export interface SessionGroup {
  /** The group's id, or the session's name when it is on its own. */
  id: string;
  grouped: boolean;
  sessions: string[];
  /** Saved layout of a group with no live session: opening it recreates it. */
  dead: boolean;
  panes: number;
  /** tmux windows, for a group of one session. */
  tabs: number;
  attached: boolean;
  shipUrl: string;
}

/** Sessions of an instance; a shared tmux server also lists other instances'. */
export function ownSessions(instance: string, sessions: TmuxSession[]): TmuxSession[] {
  const prefix = sanitize(instance) + "~";
  return sessions.filter((s) => !s.name.includes("~") || s.name.startsWith(prefix));
}

const byId = (a: SessionGroup, b: SessionGroup) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);

export function sessionGroups(instance: string, runtime: InstanceRuntime | undefined, saved: GroupLayout[]): SessionGroup[] {
  const live = ownSessions(instance, runtime?.sessions ?? []);
  const loose: SessionGroup[] = [];
  const groups = new Map<string, SessionGroup>();
  for (const s of live) {
    const gid = groupOf(instance, s.name);
    if (gid === undefined) {
      loose.push({ id: s.name, grouped: false, sessions: [s.name], dead: false, panes: 1, tabs: s.windows, attached: s.attached, shipUrl: s.shipPrUrl });
      continue;
    }
    const g = groups.get(gid);
    if (!g) {
      groups.set(gid, { id: gid, grouped: true, sessions: [s.name], dead: false, panes: 1, tabs: s.windows, attached: s.attached, shipUrl: s.shipPrUrl });
    } else {
      g.sessions.push(s.name);
      g.panes = g.sessions.length;
      g.tabs = 1;
      g.attached ||= s.attached;
      g.shipUrl ||= s.shipPrUrl;
    }
  }
  const dead = saved
    .filter((l) => !groups.has(l.groupId))
    .map<SessionGroup>((l) => ({
      id: l.groupId,
      grouped: true,
      sessions: l.sessions.length ? [...l.sessions] : [rootSession(instance, l.groupId)],
      dead: true,
      panes: l.sessions.length || l.paneCount || 1,
      tabs: 1,
      attached: false,
      shipUrl: "",
    }));
  return [...loose, ...[...groups.values()].sort(byId), ...dead.sort(byId)];
}

/** Which sessions a group opens with (internal/tui/splitpane.go, restoreSessionNames). */
export function restoreSessions(instance: string, gid: string, live: string[], saved: GroupLayout | undefined): string[] {
  const mine = live.filter((s) => inGroup(instance, s, gid));
  const order = saved?.sessions ?? [];
  if (mine.length === 0) return order.length ? [...order] : [rootSession(instance, gid)];
  const kept = order.filter((s) => mine.includes(s));
  return [...kept, ...mine.filter((s) => !kept.includes(s))];
}

/** The next free `session-N` of an instance. */
export function nextSessionName(groups: SessionGroup[]): string {
  let n = 0;
  for (const g of groups) {
    const m = /^session-(\d+)$/.exec(g.id);
    if (m) n = Math.max(n, Number(m[1]));
  }
  return `session-${n + 1}`;
}

/** What is wrong with a typed session name; "" when nothing is. */
export function sessionNameProblem(name: string, taken: SessionGroup[]): string {
  if (name.includes("~")) return "A session name cannot contain ~";
  const id = sanitize(name);
  if (taken.some((g) => g.grouped && !g.dead && g.id === id)) return `A session named ${id} already exists`;
  return "";
}

/** The group a new shipping session gets: ship, ship-2, … */
export function shipGroup(groups: SessionGroup[]): string {
  const used = new Set(groups.filter((g) => g.grouped && !g.dead).map((g) => g.id));
  if (!used.has("ship")) return "ship";
  for (let n = 2; ; n++) if (!used.has(`ship-${n}`)) return `ship-${n}`;
}

export function groupLabel(g: SessionGroup): string {
  if (g.panes > 1) return `${g.id} (${g.panes} panes)`;
  return g.tabs > 1 ? `${g.id} (${g.tabs} tabs)` : g.id;
}
