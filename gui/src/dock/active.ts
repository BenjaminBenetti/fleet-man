// Keeps the active instance that of the panel the user is in.
import type { IDockviewPanel } from "dockview-react";
import type { State } from "../api/proto.gen";
import { refKey } from "../lib/instance";
import { followed, rowKey, selectedRef, subjectOf, type Selection } from "../lib/selection";
import { data, instanceIn } from "../store/data";
import { select, ui, useUI } from "../store/ui";
import { dockApi, findPanel, kindOf } from "./dock";

/** An instance, or with none a fleet. */
export interface Subject {
  fleet: string;
  instance?: string;
}

/** What panels say they are about, by panel, where their kind does not. */
export const subjects = new Map<string, Subject>();

/** What a selection makes active, of what there still is. */
export function activeSubject(s: Selection | undefined, state: State | undefined): Subject | undefined {
  if (!s || !state?.fleets[s.fleet]) return undefined;
  if (!("instance" in s)) return { fleet: s.fleet };
  return instanceIn(state, s) ? { fleet: s.fleet, instance: s.instance } : undefined;
}

/** Makes an instance or a fleet the active one. */
export function makeActive(s: Subject | undefined): void {
  if (s && !data().state?.fleets[s.fleet]) throw new Error(`no fleet ${s.fleet}`);
  if (s?.instance && !instanceIn(data().state, { fleet: s.fleet, instance: s.instance })) throw new Error(`no instance ${s.fleet}/${s.instance}`);
  select(s && (s.instance ? { kind: "instance", fleet: s.fleet, instance: s.instance } : { kind: "fleet", fleet: s.fleet }));
  setTimeout(reveal);
}

/** Makes what the panel is about the active instance or fleet. */
export function follow(p: IDockviewPanel | undefined): void {
  const subject = p && subjectOf(kindOf(p), { ...p.params, ...subjects.get(p.id) });
  const next = subject && followed(ui().selection, subject);
  if (!next) return;
  useUI.setState({ selection: next });
  setTimeout(reveal);
}

/** The panel whose content an element is in. */
function panelAt(el: EventTarget | null): IDockviewPanel | undefined {
  return dockApi()?.panels.find((p) => {
    const content = p.view.content.element;
    return content.contains(el as Node | null) || (!!el && content.parentElement === el);
  });
}

/** Follows the user into a panel. The dock misses some moves between windows,
 * and it has nothing to tell of the panel that is active already: the selection
 * may have been moved elsewhere since. */
function enter(p: IDockviewPanel | undefined): void {
  if (!p) return;
  if (ui().activePanel !== p.id) p.group.api.setActive();
  else follow(p);
}

/** Watches for panels that the user goes into in a window. */
export function trackPanels(win: Window): void {
  const doc = win.document;
  const focused = (el: EventTarget | null) => {
    const p = panelAt(el);
    if (p && ui().activePanel !== p.id) enter(p);
  };
  win.addEventListener("pointerdown", (e) => enter(panelAt(e.target)), true);
  win.addEventListener("focusin", (e) => focused(e.target), true);
  win.addEventListener("focus", (e) => {
    if (e.target !== win) return;
    const own = dockApi()?.groups.filter((g) => g.element.ownerDocument === doc) ?? [];
    // A window of one group is that group, whatever has the focus in it.
    focused(doc.activeElement !== doc.body || own.length !== 1 ? doc.activeElement : (own[0]!.activePanel?.view.content.element ?? null));
  });
}

/** Scrolls the active instance into view where instances are listed. */
function reveal(): void {
  const s = ui().selection;
  if (!s) return;
  const show = (panel: "explorer" | "dashboard", at: string) => findPanel(panel, {})?.view.content.element.querySelector(at)?.scrollIntoView({ block: "nearest" });
  show("explorer", `[data-row="${CSS.escape(rowKey(s))}"]`);
  const r = selectedRef(s);
  if (r) show("dashboard", `[data-instance="${CSS.escape(refKey(r))}"]`);
}
