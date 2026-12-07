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

/** The panel whose tab an element is in, but for the tab's close button. */
function tabAt(el: EventTarget | null): IDockviewPanel | undefined {
  if (!(el instanceof Element) || el.closest(".tab-close")) return undefined;
  const id = el.closest<HTMLElement>("[data-tab-panel-id]")?.dataset["tabPanelId"];
  return id ? dockApi()?.getPanel(id) : undefined;
}

// The active instance moves with the panels the user goes into: by clicking
// into one or its tab, or by asking for one (opening it, stepping to it). The
// dock activates panels on its own too, and the focus moves between them
// (terminals that take it, windows that get it back): those leave the active
// instance where it is, or two panels side by side could pass it back and forth.

/** The panel the user asked for, until it is activated. */
let wanted: { id: string; until: number } | undefined;

/** Marks a panel the user asked for: its activation makes what it is about the
 * active instance. */
export function intend(id: string): void {
  wanted = { id, until: Date.now() + 2000 };
}

/** Whether the activation of a panel is one the user asked for. */
export function intended(p: IDockviewPanel | undefined): boolean {
  const w = wanted;
  if (!p || !w || w.id !== p.id || w.until < Date.now()) return false;
  wanted = undefined;
  return true;
}

/** Follows the user into a panel. The dock tells nothing of the panel that is
 * active already, though the active instance may have moved elsewhere since,
 * and it misses some moves between windows. */
function enter(p: IDockviewPanel, content: boolean): void {
  if (ui().activePanel === p.id) return follow(p);
  intend(p.id);
  // A tab's own click activates its panel.
  if (!content) return;
  p.group.api.setActive();
  // The dock tells of no change when it had the panel active already.
  if (intended(p)) follow(p);
}

/** Watches for panels that the user goes into in a window. */
export function trackPanels(win: Window): void {
  const doc = win.document;
  // The focus going into a panel activates it, so that the keys go where the
  // dock says they do; it does not move the active instance.
  const focused = (el: EventTarget | null) => {
    const p = panelAt(el);
    if (p && ui().activePanel !== p.id) p.group.api.setActive();
  };
  win.addEventListener(
    "pointerdown",
    (e) => {
      const p = panelAt(e.target);
      const tab = p ? undefined : tabAt(e.target);
      if (p || tab) enter((p ?? tab)!, !!p);
    },
    true,
  );
  win.addEventListener("focusin", (e) => focused(e.target), true);
  // A frame of another site (VS Code) keeps the user's clicks to itself; the
  // bridge's editor page says when it gets one.
  win.addEventListener("message", (e: MessageEvent<unknown>) => {
    if ((e.data as { fleet?: unknown } | null)?.fleet !== "editor-click" || !e.source) return;
    const frame = [...doc.querySelectorAll("iframe")].find((f) => f.contentWindow === e.source);
    const p = frame && panelAt(frame);
    if (p) enter(p, true);
  });
  win.addEventListener("focus", (e) => {
    if (e.target !== win) return;
    // The page does not know which frame has the focus (it can name one the
    // focus left for another), and the window gets the focus as it moves
    // between frames: going by it would pass the focus back and forth.
    if (doc.activeElement instanceof HTMLIFrameElement) return;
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
