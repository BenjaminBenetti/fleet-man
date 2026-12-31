// Session actions, with the TUI's rules (internal/tui/sessions.go).
import { bridge, errorText, rpc } from "../api/client";
import type { GroupLayout, LayoutPreset } from "../api/proto.gen";
import { closePanels, dockApi, findPanel, openPanel, type OpenOptions } from "../dock/dock";
import { desktopsOf, openDesktop } from "./desktops";
import { isRunning, type Ref } from "../lib/instance";
import { groupOf, inGroup, nextSessionName, paneSession, randomHex, restoreSessions, rootSession, sanitize, sessionGroups, sessionNameProblem, type SessionGroup } from "../lib/sessions";
import { currentInstance, data, savedLayouts } from "../store/data";
import { attempt, groupKey, notify, ui, useUI } from "../store/ui";
import { confirm, prompt } from "../ui/overlay";
import { ensureTmux } from "../term/tmux";

export function groupsOf(r: Ref): SessionGroup[] {
  return sessionGroups(r.instance, data().runtime[`${r.fleet}/${r.instance}`], savedLayouts(data().state, r));
}

export function savedLayout(r: Ref, gid: string): GroupLayout | undefined {
  const mine = written.get(groupKey(r, gid));
  if (mine && mine.until > Date.now()) return mine.layout;
  return savedLayouts(data().state, r).find((l) => l.groupId === gid);
}

/** Layouts this client just wrote. The daemon's copy comes back with its next
 * push, which may be after the panel of a session made from a preset opened:
 * that panel would lay its panes out without it. */
const written = new Map<string, { layout: GroupLayout; until: number }>();

/** Layouts this client just wrote: not pruned until the runtime shows them. */
const fresh = new Map<string, number>();
const GRACE = 15000;

export function markFresh(r: Ref, gid: string): void {
  fresh.set(groupKey(r, gid), Date.now() + GRACE);
}

const isFresh = (r: Ref, gid: string) => (fresh.get(groupKey(r, gid)) ?? 0) > Date.now();

export async function writeLayout(r: Ref, gid: string, sessions: string[], layout: string): Promise<void> {
  markFresh(r, gid);
  const saved: GroupLayout = { groupId: gid, instanceName: r.instance, fleetName: r.fleet, sessions, layout, paneCount: sessions.length };
  written.set(groupKey(r, gid), { layout: saved, until: Date.now() + GRACE });
  await rpc("SetGroupLayout", { layout: saved });
}

export function dropLayout(r: Ref, gid: string): Promise<unknown> {
  written.delete(groupKey(r, gid));
  return rpc("DeleteGroupLayout", { instanceName: r.instance, groupId: gid, fleetName: r.fleet });
}

/** Drops saved layouts whose group ended, and those of instances that are gone. */
export function pruneLayouts(): void {
  const { state, runtime } = data();
  if (!state) return;
  for (const [key, l] of Object.entries(state.groupLayouts)) {
    const fleet = l.fleetName || key.split("/", 1)[0]!;
    const r = { fleet, instance: l.instanceName };
    const inst = state.fleets[fleet]?.instances.find((i) => i.name === l.instanceName);
    if (!inst) {
      if (l.fleetName) void dropLayout(r, l.groupId).catch(() => undefined);
      continue;
    }
    if (!isRunning(inst) || isFresh(r, l.groupId)) continue;
    const live = (runtime[`${fleet}/${l.instanceName}`]?.sessions ?? []).map((s) => s.name);
    const groups = new Set(live.map((s) => groupOf(l.instanceName, s)).filter(Boolean));
    if (groups.size > 0 && !groups.has(l.groupId) && !ui().openGroups[groupKey(r, l.groupId)]) void dropLayout(r, l.groupId).catch(() => undefined);
  }
}

// ---- open ------------------------------------------------------------------------

/** Opens a session group (or a session of its own) in a panel. */
export function openGroup(r: Ref, group: string, grouped: boolean, opts?: OpenOptions): void {
  useUI.setState((s) => ({ lastGroup: { ...s.lastGroup, [`${r.fleet}/${r.instance}`]: group } }));
  openPanel("group", { fleet: r.fleet, instance: r.instance, group, grouped }, `${group} · ${r.instance}`, opts);
}

export function openSessionGroup(r: Ref, g: SessionGroup, opts?: OpenOptions): void {
  openGroup(r, g.id, g.grouped, opts);
}

/** Opens the instance's shell: its last group, else its first, else a new one. */
export function openInstanceShell(r: Ref, opts?: OpenOptions): void {
  const inst = currentInstance(r);
  if (!inst) return notify("error", `Instance ${r.fleet}/${r.instance} not found`);
  if (!isRunning(inst)) return notify("warning", "Instance must be running to create sessions");
  const groups = groupsOf(r);
  const last = ui().lastGroup[`${r.fleet}/${r.instance}`];
  const g = groups.find((x) => x.id === last) ?? groups[0];
  if (g) return openSessionGroup(r, g, opts);
  openGroup(r, randomHex(3), true, opts);
}

export function groupIsOpen(r: Ref, g: { id: string; grouped: boolean }): boolean {
  return !!findPanel("group", { fleet: r.fleet, instance: r.instance, group: g.id, grouped: g.grouped });
}

/** A group's sessions that run. */
export function liveSessions(r: Ref, group: string, grouped: boolean): string[] {
  const live = (data().runtime[`${r.fleet}/${r.instance}`]?.sessions ?? []).map((s) => s.name);
  return live.filter((s) => (grouped ? inGroup(r.instance, s, group) : s === group));
}

/** The sessions a group opens with now. */
export function sessionsFor(r: Ref, group: string, grouped: boolean): string[] {
  if (!grouped) return [group];
  const live = (data().runtime[`${r.fleet}/${r.instance}`]?.sessions ?? []).map((s) => s.name);
  return restoreSessions(r.instance, group, live, savedLayout(r, group));
}

// ---- create ------------------------------------------------------------------------

type Created = (r: Ref, gid: string, sessions: string[], layout: string) => void;
const created = new Set<Created>();

/** Tells of each group made here, with its sessions and layout: a panel still
 * open on a group of that name, whose sessions ended, takes it on. */
export function onCreated(fn: Created): () => void {
  created.add(fn);
  return () => void created.delete(fn);
}

/** Creates a session, from a layout preset when one is given. Returns its group. */
export async function createSession(r: Ref, typed: string, preset?: LayoutPreset, onInstalling?: () => void): Promise<string> {
  const inst = currentInstance(r);
  if (!isRunning(inst)) throw new Error("Instance must be running to create sessions");
  const gen = data().conn?.gen;
  await ensureTmux(r, onInstalling);
  if (gen !== data().conn?.gen) throw new Error("That connection is gone");
  const groups = groupsOf(r);
  if (!preset) {
    const name = typed.trim() || nextSessionName(groups);
    const problem = sessionNameProblem(name, groups);
    if (problem) throw new Error(problem);
    const gid = sanitize(name);
    await bridge().call("session.create", { ...r, session: rootSession(r.instance, gid) });
    created.forEach((fn) => fn(r, gid, [rootSession(r.instance, gid)], ""));
    notify("success", "Session created");
    return gid;
  }
  const name = typed.trim() || preset.name;
  if (name.includes("~")) throw new Error("A session name cannot contain ~");
  let gid = sanitize(name);
  if (groups.some((g) => g.id === gid && !g.dead)) gid = randomHex(3);
  const panes = Math.max(1, preset.paneCommands.length);
  const sessions = [rootSession(r.instance, gid), ...Array.from({ length: panes - 1 }, () => paneSession(r.instance, gid))];
  await bridge().call("session.preset", { ...r, sessions, commands: preset.paneCommands.length ? preset.paneCommands : [""] });
  await writeLayout(r, gid, sessions, preset.layout).catch((e: unknown) => notify("warning", `Could not save the layout: ${errorText(e)}`));
  created.forEach((fn) => fn(r, gid, sessions, preset.layout));
  notify("success", `Session ${gid} created (${panes === 1 ? "1 pane" : `${panes} panes`})`);
  return gid;
}

// ---- rename ------------------------------------------------------------------------

export async function renameGroup(r: Ref, g: SessionGroup): Promise<void> {
  const groups = groupsOf(r);
  await prompt({
    title: "Rename session",
    label: "Name",
    value: g.id,
    placeholder: "new-session-name",
    submit: "Rename",
    validate: (v) => (sanitize(v) === g.id ? "" : sessionNameProblem(v, groups)),
    run: (v) => renameTo(r, g, v),
  });
}

async function renameTo(r: Ref, g: SessionGroup, typed: string): Promise<void> {
  const to = sanitize(typed);
  if (to === g.id) return;
  if (!g.grouped) {
    await bridge().call("session.rename", { ...r, from: g.id, to: typed });
    reopen(r, g.id, false, to);
    notify("success", `Renamed session ${g.id} → ${to}`);
    return;
  }
  const saved = savedLayout(r, g.id);
  // The runtime keeps the old names for a moment.
  markFresh(r, g.id);
  markFresh(r, to);
  const res = await bridge().call<{ group: string; sessions: Record<string, string> }>("session.renameGroup", { ...r, from: g.id, to: typed });
  if (saved) {
    const from = rootSession(r.instance, g.id);
    const next = saved.sessions.map((s) => res.sessions[s] ?? (inGroup(r.instance, s, g.id) ? rootSession(r.instance, to) + s.slice(from.length) : s));
    await dropLayout(r, g.id).catch(() => undefined);
    await writeLayout(r, to, next, saved.layout).catch(() => undefined);
  }
  reopen(r, g.id, true, to);
  notify("success", `Renamed session ${g.id} → ${to}`);
}

/** Moves an open panel onto the group's new name. */
function reopen(r: Ref, from: string, grouped: boolean, to: string): void {
  const params = { fleet: r.fleet, instance: r.instance, group: from, grouped };
  const p = findPanel("group", params);
  if (!p) return;
  openGroup(r, to, grouped, { beside: p.id, direction: "within" });
  p.api.close();
}

// ---- delete ------------------------------------------------------------------------

export async function deleteGroup(r: Ref, g: SessionGroup, ask = true): Promise<void> {
  if (ask && !(await confirm({ title: "Delete session", body: `Remove session ${g.id} from ${r.fleet}/${r.instance}?`, confirm: "Delete", danger: true }))) return;
  closePanels((kind, p) => kind === "group" && p["fleet"] === r.fleet && p["instance"] === r.instance && p["group"] === g.id);
  await attempt(async () => {
    if (!g.dead) {
      if (g.grouped) await bridge().call("session.killGroup", { ...r, group: g.id });
      else await bridge().call("session.kill", { ...r, session: g.id });
    }
    notify("success", `Deleted session ${g.id}`);
  }, "Failed to delete session: ");
  if (g.grouped) await dropLayout(r, g.id).catch(() => undefined);
  useUI.setState((s) => {
    const { [`${r.fleet}/${r.instance}`]: last, ...rest } = s.lastGroup;
    return last === g.id ? { lastGroup: rest } : {};
  });
}

/** Ends one pane's session. */
export function killSession(r: Ref, session: string): Promise<unknown> {
  return bridge().call("session.kill", { ...r, session });
}

// ---- cycle ---------------------------------------------------------------------------

/** Steps through the explorer's order, keeping desktop ids and tmux names
 * separate even if a user gives a group the same name as a desktop id. */
export function cycleGroups(r: Ref, current: string, step: 1 | -1): void {
  const active = ui().activePanel;
  const desktop = !current && active ? dockApi()?.getPanel(active)?.params?.["desktop"] : undefined;
  const sessions = [
    ...groupsOf(r).map((g) => ({ here: g.id === current, open: () => openSessionGroup(r, g) })),
    ...desktopsOf(r).map((d) => ({ here: d.id === desktop, open: () => openDesktop(r, d) })),
  ];
  if (sessions.length < 2) return;
  const at = sessions.findIndex((s) => s.here);
  sessions[at < 0 ? (step > 0 ? 0 : sessions.length - 1) : (at + step + sessions.length) % sessions.length]?.open();
}
