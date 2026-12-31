// What the palette searches: every command, and every action of every fleet,
// instance, session and automation, taken from their menus.
import { Anchor, Bot, Monitor, SquareTerminal, Workflow as WorkflowIcon, Zap } from "lucide-react";
import type { ReactNode } from "react";
import type { Fleet, Instance } from "./api/proto.gen";
import { switchTo } from "./actions/armada";
import { editItem, itemMenu, type List } from "./actions/automation";
import { openInstance } from "./actions/instances";
import { desktopMenu, fleetMenu, instanceMenu, sessionMenu } from "./actions/menus";
import { desktopsOf, openDesktop } from "./actions/desktops";
import { groupsOf, openSessionGroup } from "./actions/sessions";
import { commands, currentFleet, currentRef, type Command } from "./commands";
import { displayName, isRunning, refKey, STATUS, type Ref } from "./lib/instance";
import { groupLabel } from "./lib/sessions";
import { desktopLabel } from "./lib/desktops";
import { data } from "./store/data";
import { Dot } from "./ui/basic";
import type { MenuItem } from "./ui/overlay";

/** Other words for what a menu calls it. */
const ALSO: Record<string, string> = {
  "Open shell": "terminal session attach",
  "New session…": "create terminal desktop environment kde gnome xfce hyprland mate lxqt cinnamon",
  "Plain shell": "terminal bash",
  "External terminal": "window",
  "Application": "app map containers docker compose kubernetes pods services logs",
  "VS Code": "editor ide files",
  "VS Code (desktop)": "editor ide external remote ssh",
  Browser: "web chrome",
  "Port forwards…": "ports network",
  Logs: "output creation",
  Rebuild: "recreate container",
  Clone: "duplicate copy",
  "Copy files in…": "upload",
  "Copy a file out…": "download",
  "Open pull request": "pr github",
  "Ship pull request": "pr merge",
  "Edit…": "rename name",
  Delete: "remove destroy down",
  "Delete…": "remove",
  "Delete fleet": "remove destroy",
  "Fleet settings": "edit options configure mounts agents gpu accelerator",
  "Automation panel": "triggers agents workflows",
};

const AUTOMATION: { list: List; one: string; icon: ReactNode }[] = [
  { list: "triggers", one: "trigger", icon: <Zap size={14} /> },
  { list: "agents", one: "agent", icon: <Bot size={14} /> },
  { list: "workflows", one: "workflow", icon: <WorkflowIcon size={14} /> },
];

interface Of {
  id: string;
  /** What its actions are done to, which their titles start with. */
  name: string;
  group: string;
  words?: string;
}

/** A menu's actions, then those of its submenus. */
function flatten(items: MenuItem[], of: Of, skip: string[] = [], path = ""): Command[] {
  const nested: Command[] = [];
  const direct = items.flatMap((it): Command[] => {
    if (typeof it.label !== "string" || it.disabled || skip.includes(it.label)) return [];
    const label = path ? `${path}: ${it.label}` : it.label;
    if (it.items) nested.push(...flatten(it.items, of, skip, label));
    const run = it.run;
    if (!run) return [];
    return [{ id: `${of.id}/${label}`, title: `${of.name} · ${label}`, group: of.group, icon: it.icon, danger: it.danger, words: `${of.words ?? ""} ${ALSO[it.label] ?? ""}`, run }];
  });
  return [...direct, ...nested];
}

/** Fleets and their instances, with those the user is in first. */
function fleets(): Fleet[] {
  const here = currentFleet();
  const { state, hiddenFleets } = data();
  return Object.values(state?.fleets ?? {})
    .filter((f) => !hiddenFleets[f.name])
    .sort((a, b) => Number(b.name === here) - Number(a.name === here) || (a.name < b.name ? -1 : 1));
}

function instances(f: Fleet): Instance[] {
  const here = currentRef();
  const first = (i: Instance) => Number(here?.fleet === f.name && here.instance === i.name);
  return [...f.instances].sort((a, b) => first(b) - first(a));
}

const wordsOf = (f: Fleet, i: Instance) => `${f.name} ${i.name} ${i.tag ?? ""}`;

function instanceCommand(f: Fleet, i: Instance): Command {
  return { id: `go.${f.name}/${i.name}`, title: displayName(i), group: f.name, icon: <Dot tone={STATUS[i.status].tone} />, words: `${wordsOf(f, i)} instance ${STATUS[i.status].word}`, run: () => openInstance({ fleet: f.name, instance: i.name }) };
}

function sessionCommands(f: Fleet, i: Instance): Command[] {
  const r = { fleet: f.name, instance: i.name };
  if (!isRunning(i)) return [];
  return [
    ...groupsOf(r).map((g) => ({ id: `go.${refKey(r)}/${g.id}`, title: `${displayName(i)} · ${groupLabel(g)}`, group: f.name, icon: <SquareTerminal size={14} />, words: `${wordsOf(f, i)} session`, run: () => openSessionGroup(r, g) })),
    ...desktopsOf(r).map((d) => ({ id: `go.desktop.${refKey(r)}/${d.id}`, title: `${displayName(i)} · ${d.name} · ${desktopLabel(d)}`, group: f.name, icon: <Monitor size={14} />, words: `${wordsOf(f, i)} desktop session`, run: () => openDesktop(r, d) })),
  ];
}

function instanceActions(f: Fleet, i: Instance): Command[] {
  const r: Ref = { fleet: f.name, instance: i.name };
  const name = displayName(i);
  const of = { group: f.name, words: wordsOf(f, i) };
  return [
    ...flatten(instanceMenu(r, [r]), { ...of, id: `instance.${refKey(r)}`, name }),
    ...(isRunning(i) ? groupsOf(r) : []).flatMap((g) => flatten(sessionMenu(r, g), { ...of, id: `session.${refKey(r)}/${g.id}`, name: `${name} · ${g.id}` }, ["Open", "Show"])),
    ...(isRunning(i) ? desktopsOf(r) : []).flatMap((d) => flatten(desktopMenu(r, d), { ...of, id: `desktop.${refKey(r)}/${d.id}`, name: `${name} · ${d.name} · ${desktopLabel(d)}`, words: `${of.words} desktop session` }, ["Open", "Show"])),
  ];
}

function fleetActions(f: Fleet): Command[] {
  return [
    ...flatten(fleetMenu(f), { id: `fleet.${f.name}`, name: f.name, group: "Fleet" }, ["New fleet…"]),
    ...AUTOMATION.filter((x) => x.list !== "workflows").map(({ list, one, icon }) => ({ id: `fleet.${f.name}/new.${one}`, title: `${f.name} · New ${one}…`, group: "Fleet", icon, words: "add automation", run: () => editItem(f.name, list, "") })),
    ...AUTOMATION.flatMap(({ list, one, icon }) =>
      (f.settings?.[list] ?? []).flatMap(({ name }) => [
        { id: `${one}.${f.name}/${name}`, title: name, group: `${f.name} ${one}`, icon, words: "automation edit open", run: () => editItem(f.name, list, name) },
        ...flatten(itemMenu(f.name, list, name), { id: `${one}.${f.name}/${name}`, name, group: `${f.name} ${one}`, words: "automation" }, ["Edit", "Open the editor"]),
      ]),
    ),
  ];
}

const armada = (): Command[] =>
  data().armada.entries.filter((e) => !e.current).map((e) => ({ id: `armada.${e.key}`, title: `Switch to ${e.name}`, group: "Armada", icon: <Anchor size={14} />, words: `remote daemon connect ${e.url ?? ""}`, run: () => void switchTo(e) }));

/** Instances and their sessions. */
function destinations(): Command[] {
  return fleets().flatMap((f) => instances(f).flatMap((i) => [instanceCommand(f, i), ...sessionCommands(f, i)]));
}

/** All there is to search. */
export function everything(): Command[] {
  const general = commands().filter((c) => !c.here);
  const actions = withKeys(fleets().flatMap((f) => [...instances(f).flatMap((i) => instanceActions(f, i)), ...fleetActions(f)]));
  return [...general, ...destinations(), ...actions, ...armada()];
}

/** The shortcuts act on where the user is, so only those actions show them. */
function withKeys(list: Command[]): Command[] {
  const r = currentRef();
  const keys = new Map(commands().map((c) => [c.id, c.keys]));
  const of = new Map([[`instance.${r ? refKey(r) : ""}/New session…`, keys.get("session.new")], [`fleet.${currentFleet()}/New instance…`, keys.get("instance.new")]]);
  return list.map((c) => ({ ...c, keys: of.get(c.id) ?? c.keys }));
}

export interface Section {
  title: string;
  items: Command[];
}

/** What the palette offers before anything is typed: what can be done here. */
export function suggestions(): Section[] {
  const r = currentRef();
  const f = fleets()[0];
  const i = r && f?.name === r.fleet ? f.instances.find((x) => x.name === r.instance) : undefined;
  const menu = (prefix: string, from: Command[]) => from.filter((c) => c.id.startsWith(prefix) && !c.danger && !c.id.slice(prefix.length).includes(": "));
  const every = withKeys([...(f ? fleetActions(f) : []), ...(f && i ? instanceActions(f, i) : [])]);
  const general = commands().filter((c) => !c.here && !/^(theme|settings)\./.test(c.id));
  const pane = general.filter((c) => /^(pane|group)\./.test(c.id));
  const others = fleets().flatMap((x) => instances(x).filter((y) => y !== i).map((y) => instanceCommand(x, y)));
  return [
    { title: i ? displayName(i) : "Terminal", items: [...(f && i ? sessionCommands(f, i) : []), ...(r && i ? menu(`instance.${refKey(r)}/`, every) : []), ...pane] },
    { title: f?.name ?? "", items: f ? menu(`fleet.${f.name}/`, every) : [] },
    { title: "Go to", items: others.slice(0, 12) },
    { title: "Everywhere", items: [...general.filter((c) => !pane.includes(c)), ...armada()] },
  ].filter((s) => s.items.length > 0);
}
