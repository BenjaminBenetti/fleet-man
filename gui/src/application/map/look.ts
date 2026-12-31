// What the reader looks at: what that lights up, and what has to be in view.
import type { Highlight } from "../shared/highlight";
import type { Selection } from "../model";
import type { Lit } from "./Ground";
import type { Line, Scene } from "./prepare";

/** What is chosen, as it stands on the map. */
export interface Chosen { item?: string; line?: string }
export interface Look {
  /** When it changes the map moves, if it has to. */
  key: string;
  /** Has to be in view, and what to have in view besides, with how much it matters. */
  must: readonly string[]; near: ReadonlyMap<string, number>;
}
export const lineOf = (scene: Scene, edge: string | undefined): Line | undefined => (edge === undefined ? undefined : scene.lines.find((l) => l.edges.some((e) => e.id === edge)));

export function litBy(scene: Scene, chosen: Chosen | undefined, path: Highlight | undefined, plumbing: boolean): Lit | undefined {
  if (path) {
    const line = new Map(path.edges.flatMap((id) => { const l = lineOf(scene, id); return l ? [[id, l.id] as const] : []; }));
    return {
      items: new Set(path.nodes.flatMap((id) => scene.itemOf.get(id) ?? [])), lines: new Set(line.values()),
      way: { notes: new Map([...line].flatMap(([id, l]) => (path.notes?.[id] ? [[l, path.notes[id]] as const] : []))), line: line.get(path.wrong?.edge ?? ""), item: scene.itemOf.get(path.wrong?.node ?? "") },
    };
  }
  if (chosen?.item) {
    const own = scene.lines.filter((l) => (l.from === chosen.item || l.to === chosen.item) && (plumbing || !l.plumbing));
    return { items: new Set([chosen.item, ...own.flatMap((l) => [l.from, l.to])]), lines: new Set(own.map((l) => l.id)) };
  }
  const l = chosen?.line && scene.lines.find((x) => x.id === chosen.line);
  return l ? { items: new Set([l.from, l.to]), lines: new Set([l.id]) } : undefined;
}

/** What the map has to show while details are open. */
export function lookAt(scene: Scene, selection: Selection, chosen: Chosen | undefined, path: Highlight | undefined, lit: Lit | undefined): Pick<Look, "must" | "near"> {
  const line = (id: string | undefined) => scene.lines.find((l) => l.id === id);
  if (path) {
    const wrong = line(lit?.way?.line), at = chosen?.item ? [chosen.item] : wrong ? [wrong.from, wrong.to] : lit?.way?.item ? [lit.way.item] : [];
    return { must: at, near: new Map([...(lit?.items ?? [])].map((id) => [id, 1])) };
  }
  if (chosen?.item) return { must: [chosen.item], near: new Map([...(lit?.items ?? [])].filter((id) => id !== chosen.item).map((id) => [id, scene.lines.some((l) => (l.from === id || l.to === id) && lit!.lines.has(l.id) && (l.errors ?? 0) >= 0.01) ? 1.5 : 1])) };
  const l = line(chosen?.line);
  if (l) return { must: [l.from, l.to], near: new Map() };
  // The logs or the traces of everything: as much as there is room for.
  return { must: [], near: selection ? new Map() : new Map(scene.items.map((i) => [i.id, i.trouble ? 1 : 0.3])) };
}
