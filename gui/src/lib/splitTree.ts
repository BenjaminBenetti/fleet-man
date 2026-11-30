// The split tree of a session group, and its conversion from and to the tmux
// layout string the TUI saves (internal/tui/layout_preview.go). The string
// describes the TUI's whole window: its first leaf is the fleet list's own
// pane, which a tree here does not have.

export interface Leaf {
  kind: "leaf";
  session: string;
}

export interface Split {
  kind: "split";
  dir: "row" | "column";
  children: Tree[];
  /** Shares of the container, summing to 1. */
  weights: number[];
}

export type Tree = Leaf | Split;

export const leaf = (session: string): Leaf => ({ kind: "leaf", session });

export function leaves(t: Tree): string[] {
  return t.kind === "leaf" ? [t.session] : t.children.flatMap(leaves);
}

const even = (n: number) => Array.from({ length: n }, () => 1 / n);

export function stack(sessions: string[]): Tree {
  if (sessions.length === 1) return leaf(sessions[0]!);
  return { kind: "split", dir: "column", children: sessions.map(leaf), weights: even(sessions.length) };
}

function normalizeWeights(w: number[]): number[] {
  const sum = w.reduce((a, b) => a + b, 0);
  return sum > 0 ? w.map((x) => x / sum) : even(w.length);
}

/** Flattens same-direction nesting and containers of one. */
export function simplify(t: Tree): Tree {
  if (t.kind === "leaf") return t;
  const children: Tree[] = [];
  const weights: number[] = [];
  t.children.map(simplify).forEach((c, i) => {
    const w = t.weights[i] ?? 0;
    if (c.kind === "split" && c.dir === t.dir) {
      c.children.forEach((cc, j) => {
        children.push(cc);
        weights.push(w * (c.weights[j] ?? 0));
      });
    } else {
      children.push(c);
      weights.push(w);
    }
  });
  if (children.length === 1) return children[0]!;
  return { kind: "split", dir: t.dir, children, weights: normalizeWeights(weights) };
}

export function removeLeaf(t: Tree, session: string): Tree | undefined {
  if (t.kind === "leaf") return t.session === session ? undefined : t;
  const children: Tree[] = [];
  const weights: number[] = [];
  t.children.forEach((c, i) => {
    const kept = removeLeaf(c, session);
    if (!kept) return;
    children.push(kept);
    weights.push(t.weights[i] ?? 0);
  });
  if (children.length === 0) return undefined;
  return simplify({ kind: "split", dir: t.dir, children, weights: normalizeWeights(weights) });
}

export type Side = "left" | "right" | "top" | "bottom";

/** Puts `added` next to a leaf. */
export function insertBeside(t: Tree, target: string, side: Side, added: Tree): Tree {
  if (t.kind === "leaf") {
    if (t.session !== target) return t;
    const before = side === "left" || side === "top";
    return simplify({
      kind: "split",
      dir: side === "left" || side === "right" ? "row" : "column",
      children: before ? [added, t] : [t, added],
      weights: [0.5, 0.5],
    });
  }
  return simplify({ ...t, children: t.children.map((c) => insertBeside(c, target, side, added)) });
}

export function replaceLeaf(t: Tree, from: string, to: string): Tree {
  if (t.kind === "leaf") return t.session === from ? leaf(to) : t;
  return { ...t, children: t.children.map((c) => replaceLeaf(c, from, to)) };
}

export function swapLeaves(t: Tree, a: string, b: string): Tree {
  if (t.kind === "leaf") return t.session === a ? leaf(b) : t.session === b ? leaf(a) : t;
  return { ...t, children: t.children.map((c) => swapLeaves(c, a, b)) };
}

/** Sets the weights of the split at `path` (child indexes from the root). */
export function setWeights(t: Tree, path: number[], weights: number[]): Tree {
  if (t.kind === "leaf") return t;
  if (path.length === 0) return { ...t, weights: normalizeWeights(weights) };
  const [head, ...rest] = path;
  return { ...t, children: t.children.map((c, i) => (i === head ? setWeights(c, rest, weights) : c)) };
}

// ---- tmux layout strings -------------------------------------------------------

interface Cell {
  w: number;
  h: number;
  x: number;
  y: number;
  dir?: "row" | "column";
  children?: Cell[];
}

function parseCells(body: string): Cell | undefined {
  let at = 0;
  const num = (): number => {
    const m = /^\d+/.exec(body.slice(at));
    if (!m) throw new Error("layout");
    at += m[0].length;
    return Number(m[0]);
  };
  const eat = (c: string): void => {
    if (body[at] !== c) throw new Error("layout");
    at++;
  };
  const cell = (): Cell => {
    const w = num();
    eat("x");
    const h = num();
    eat(",");
    const x = num();
    eat(",");
    const y = num();
    const open = body[at];
    if (open === "{" || open === "[") {
      at++;
      const children = [cell()];
      while (body[at] === ",") {
        at++;
        children.push(cell());
      }
      eat(open === "{" ? "}" : "]");
      return { w, h, x, y, dir: open === "{" ? "row" : "column", children };
    }
    eat(",");
    num();
    return { w, h, x, y };
  };
  try {
    const c = cell();
    return at === body.length ? c : undefined;
  } catch {
    return undefined;
  }
}

function cellLeaves(c: Cell): Cell[] {
  return c.children ? c.children.flatMap(cellLeaves) : [c];
}

function dropFirst(c: Cell): Cell | undefined {
  if (!c.children) return undefined;
  const first = dropFirst(c.children[0]!);
  const children = first ? [first, ...c.children.slice(1)] : c.children.slice(1);
  if (children.length === 1) return children[0];
  return { ...c, children };
}

const byPosition = (a: Cell, b: Cell) => a.y - b.y || a.x - b.x;

/** The number of panes a saved layout string has; 0 when it is unreadable. */
export function layoutPanes(layout: string): number {
  const c = parseCells(layout.replace(/^[0-9a-f]{4},/, ""));
  return c ? cellLeaves(c).length - 1 : 0;
}

/** Reads a saved layout for these sessions (in top-left order), falling back
 * to an even stack when it does not fit them. */
export function fromLayout(layout: string, sessions: string[]): Tree {
  if (sessions.length <= 1) return leaf(sessions[0] ?? "");
  const whole = /^[0-9a-f]{4},/.test(layout) ? parseCells(layout.slice(5)) : undefined;
  const root = whole && dropFirst(whole);
  if (!root || cellLeaves(root).length !== sessions.length) return stack(sessions);
  const names = new Map<Cell, string>();
  [...cellLeaves(root)].sort(byPosition).forEach((c, i) => names.set(c, sessions[i]!));
  const build = (c: Cell): Tree => {
    if (!c.children || !c.dir) return leaf(names.get(c)!);
    const dir = c.dir;
    return {
      kind: "split",
      dir,
      children: c.children.map(build),
      weights: normalizeWeights(c.children.map((k) => (dir === "row" ? k.w : k.h))),
    };
  };
  return simplify(build(root));
}

const W = 240;
const H = 60;

function shares(total: number, weights: number[]): number[] {
  const room = total - (weights.length - 1);
  const out = weights.map((w) => Math.max(2, Math.floor(room * w)));
  // The last child takes the rounding; if the minimums overshot, the widest
  // ones give it back.
  let rest = room - out.reduce((a, b) => a + b, 0);
  while (rest < 0) {
    const i = out.indexOf(Math.max(...out));
    out[i]!--;
    rest++;
  }
  out[out.length - 1]! += rest;
  return out;
}

function checksum(s: string): string {
  let c = 0;
  for (let i = 0; i < s.length; i++) {
    c = (c >> 1) | ((c & 1) << 15);
    c = (c + s.charCodeAt(i)) & 0xffff;
  }
  return c.toString(16).padStart(4, "0");
}

/** Writes a tree as the tmux layout the TUI restores, with the sessions in the
 * order its panes are numbered in. */
export function toLayout(tree: Tree): { layout: string; sessions: string[] } {
  const t = simplify(tree);
  const groupW = Math.round(W * 0.7);
  const listW = W - 1 - groupW;
  let id = 1;
  const rects: { x: number; y: number; session: string }[] = [];
  const emit = (n: Tree, w: number, h: number, x: number, y: number): string => {
    if (n.kind === "leaf") {
      rects.push({ x, y, session: n.session });
      return `${w}x${h},${x},${y},${id++}`;
    }
    const parts: string[] = [];
    if (n.dir === "row") {
      let cx = x;
      shares(w, n.weights).forEach((cw, i) => {
        parts.push(emit(n.children[i]!, cw, h, cx, y));
        cx += cw + 1;
      });
      return `${w}x${h},${x},${y}{${parts.join(",")}}`;
    }
    let cy = y;
    shares(h, n.weights).forEach((ch, i) => {
      parts.push(emit(n.children[i]!, w, ch, x, cy));
      cy += ch + 1;
    });
    return `${w}x${h},${x},${y}[${parts.join(",")}]`;
  };
  const list = `${listW}x${H},0,0,0`;
  let body: string;
  if (t.kind === "split" && t.dir === "row") {
    const parts: string[] = [];
    let cx = listW + 1;
    shares(groupW, t.weights).forEach((cw, i) => {
      parts.push(emit(t.children[i]!, cw, H, cx, 0));
      cx += cw + 1;
    });
    body = `${W}x${H},0,0{${list},${parts.join(",")}}`;
  } else {
    body = `${W}x${H},0,0{${list},${emit(t, groupW, H, listW + 1, 0)}}`;
  }
  rects.sort((a, b) => a.y - b.y || a.x - b.x);
  return { layout: `${checksum(body)},${body}`, sessions: rects.map((r) => r.session) };
}

/** Whether two trees look the same, ignoring the rounding of a round trip
 * through a layout string. */
export function sameTree(a: Tree, b: Tree): boolean {
  if (a.kind === "leaf" || b.kind === "leaf") return a.kind === "leaf" && b.kind === "leaf" && a.session === b.session;
  if (a.dir !== b.dir || a.children.length !== b.children.length) return false;
  return a.children.every((c, i) => Math.abs((a.weights[i] ?? 0) - (b.weights[i] ?? 0)) < 0.025 && sameTree(c, b.children[i]!));
}

// ---- geometry --------------------------------------------------------------------

export interface Placed {
  session: string;
  x: number;
  y: number;
  w: number;
  h: number;
}

/** A border between two children that can be dragged. */
export interface Gutter {
  path: number[];
  index: number;
  dir: "row" | "column";
  x: number;
  y: number;
  /** Its length along the border, and the size of the container it divides. */
  len: number;
  span: number;
}

/** Where each pane and border is, in fractions of the whole. */
export function place(t: Tree): { panes: Placed[]; gutters: Gutter[] } {
  const panes: Placed[] = [];
  const gutters: Gutter[] = [];
  const walk = (n: Tree, x: number, y: number, w: number, h: number, path: number[]) => {
    if (n.kind === "leaf") {
      panes.push({ session: n.session, x, y, w, h });
      return;
    }
    let at = 0;
    n.children.forEach((c, i) => {
      const share = n.weights[i] ?? 0;
      if (n.dir === "row") walk(c, x + at * w, y, share * w, h, [...path, i]);
      else walk(c, x, y + at * h, w, share * h, [...path, i]);
      at += share;
      if (i < n.children.length - 1) {
        gutters.push(
          n.dir === "row" ? { path, index: i, dir: "row", x: x + at * w, y, len: h, span: w } : { path, index: i, dir: "column", x, y: y + at * h, len: w, span: h },
        );
      }
    });
  };
  walk(t, 0, 0, 1, 1, []);
  return { panes, gutters };
}

export function splitAt(t: Tree, path: number[]): Split | undefined {
  let n: Tree = t;
  for (const i of path) {
    if (n.kind === "leaf") return undefined;
    n = n.children[i]!;
  }
  return n.kind === "split" ? n : undefined;
}
