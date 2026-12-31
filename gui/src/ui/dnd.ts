// What is being dragged. Every window of the GUI shares this module, so a drag
// may end in another window.
import type { DragEvent } from "react";
import type { Ref } from "../lib/instance";

export type Payload =
  | { kind: "instance"; refs: Ref[] }
  | { kind: "session"; ref: Ref; group: string; grouped: boolean }
  | { kind: "desktop"; ref: Ref; desktop: string }
  | { kind: "pane"; ref: Ref; key: string; session: string }
  | { kind: "order"; list: string; name: string }
  | { kind: "agent"; fleet: string; name: string }
  | { kind: "decision"; fleet: string }
  | { kind: "notify" | "start"; fleet: string }
  | { kind: "color"; color: string };

let current: Payload | undefined;

const TYPE = "application/x-fleet-gui";

export function startDrag(e: DragEvent, p: Payload, text = ""): void {
  current = p;
  e.stopPropagation();
  e.dataTransfer.setData(TYPE, p.kind);
  if (text) e.dataTransfer.setData("text/plain", text);
  e.dataTransfer.effectAllowed = "copyMove";
}

export function endDrag(): void {
  current = undefined;
}

/** The GUI's own payload of a drag, when it is one of ours. */
export function dragged(e: { dataTransfer: DataTransfer | null }): Payload | undefined {
  return e.dataTransfer?.types.includes(TYPE) ? current : undefined;
}

export const hasFiles = (e: DragEvent) => e.dataTransfer.types.includes("Files");

export type Zone = "left" | "right" | "top" | "bottom" | "center";

/** The part of an element the pointer is over. */
export function zoneOf(e: DragEvent, el: HTMLElement): Zone {
  const r = el.getBoundingClientRect();
  const x = (e.clientX - r.left) / r.width;
  const y = (e.clientY - r.top) / r.height;
  const edges: [Zone, number][] = [["left", x], ["right", 1 - x], ["top", y], ["bottom", 1 - y]];
  const [zone, d] = edges.reduce((a, b) => (b[1] < a[1] ? b : a));
  return d < 0.28 ? zone : "center";
}

/** Restores a saved order, keeping new items at the end in their original order. */
export function inSavedOrder<T extends { name: string }>(items: T[], order: string[] | undefined): T[] {
  if (!Array.isArray(order) || !order.length) return items;
  const rank = new Map(order.map((name, i) => [name, i]));
  return items.toSorted((a, b) => (rank.get(a.name) ?? order.length) - (rank.get(b.name) ?? order.length));
}

/** Where `name` goes when it is dropped on `target`: its place. */
export function dropOn(names: string[], name: string, target: string): string[] {
  const to = names.indexOf(target);
  const down = names.indexOf(name) < to;
  return reorder(names, name, down ? names[to + 1] : target);
}

/** Reorders a list: moves `name` before `before`, or to the end. */
export function reorder(names: string[], name: string, before: string | undefined): string[] {
  const rest = names.filter((n) => n !== name);
  const at = before === undefined ? rest.length : rest.indexOf(before);
  rest.splice(at < 0 ? rest.length : at, 0, name);
  return rest;
}
