// What a saved window layout holds: the dock's own JSON, read for a preview.

/** A group of tabs where the layout puts it, and how much of its row or column
 * it takes. */
export interface LayoutLeaf {
  kind: "leaf";
  size: number;
  /** The panel shown, then the others, by title. */
  titles: string[];
}

export interface LayoutSplit {
  kind: "split";
  size: number;
  /** Side by side, or one above the other. */
  row: boolean;
  children: LayoutNode[];
}

export type LayoutNode = LayoutLeaf | LayoutSplit;

export interface LayoutShape {
  /** The main window's groups; undefined when it has none. */
  root?: LayoutNode;
  /** Width over height, of the main window when it was saved. */
  aspect: number;
  panels: number;
  /** Groups in windows of their own, and floating over the main one. */
  windows: number;
  floating: number;
}

type Json = Record<string, unknown>;
const obj = (v: unknown): Json | undefined => (v && typeof v === "object" && !Array.isArray(v) ? (v as Json) : undefined);
const num = (v: unknown, or: number) => (typeof v === "number" && Number.isFinite(v) && v > 0 ? v : or);

/** Reads a layout's dock JSON. What it does not know it leaves out. */
export function layoutShape(dock: unknown): LayoutShape {
  const d = obj(dock) ?? {};
  const panels = obj(d["panels"]) ?? {};
  const title = (id: unknown) => {
    const p = obj(panels[String(id)]);
    return typeof p?.["title"] === "string" && p["title"] ? p["title"] : String(id);
  };
  const node = (v: unknown, row: boolean, depth: number): LayoutNode | undefined => {
    const n = obj(v);
    if (!n || depth > 32) return undefined;
    const size = num(n["size"], 1);
    if (n["type"] === "leaf") {
      const data = obj(n["data"]) ?? {};
      const views = Array.isArray(data["views"]) ? data["views"].map(String) : [];
      if (views.length === 0) return undefined;
      const shown = typeof data["activeView"] === "string" && views.includes(data["activeView"]) ? data["activeView"] : views[0]!;
      return { kind: "leaf", size, titles: [shown, ...views.filter((x) => x !== shown)].map(title) };
    }
    if (n["type"] !== "branch" || !Array.isArray(n["data"])) return undefined;
    const children = n["data"].map((c) => node(c, !row, depth + 1)).filter((c): c is LayoutNode => !!c);
    if (children.length === 0) return undefined;
    // A split of one is what it holds.
    if (children.length === 1) return { ...children[0]!, size };
    return { kind: "split", size, row, children };
  };
  const grid = obj(d["grid"]) ?? {};
  const count = (k: string) => (Array.isArray(d[k]) ? (d[k] as unknown[]).length : 0);
  return {
    root: node(grid["root"], grid["orientation"] !== "VERTICAL", 0),
    aspect: Math.min(4, Math.max(0.5, num(grid["width"], 16) / num(grid["height"], 10))),
    panels: Object.keys(panels).length,
    windows: count("popoutGroups"),
    floating: count("floatingGroups"),
  };
}
