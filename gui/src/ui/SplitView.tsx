import { useRef, useState } from "react";
import type { CSSProperties, DragEvent, PointerEvent as ReactPointerEvent, ReactNode } from "react";
import { place, setWeights, splitAt, type Gutter, type Placed, type Tree } from "../lib/splitTree";
import { cx } from "./basic";
import { zoneOf, type Zone } from "./dnd";

interface Props {
  tree: Tree;
  /** Every step of a border's drag. */
  onTree: (t: Tree) => void;
  /** The end of a border's drag. */
  onCommit?: () => void;
  pane: (p: Placed) => ReactNode;
  /** Whether a drag may end on this pane, and what its end does. */
  accept?: (e: DragEvent, session: string) => boolean | "center";
  onDropPane?: (e: DragEvent, session: string, zone: Zone) => void;
  className?: string;
  /** Show only this pane. */
  zoomed?: string;
}

const MIN = 0.06;

/** Panes side by side, their borders and their drop zones. A pane keeps its
 * element whatever the tree around it becomes. */
export function SplitView({ tree, onTree, onCommit, pane, accept, onDropPane, className, zoomed }: Props) {
  const root = useRef<HTMLDivElement>(null);
  const [over, setOver] = useState<{ session: string; zone: Zone }>();
  const latest = useRef(tree);
  latest.current = tree;
  const { panes, gutters } = place(tree);

  const drag = (g: Gutter) => (e: ReactPointerEvent<HTMLDivElement>) => {
    const el = root.current;
    const split = splitAt(tree, g.path);
    if (!el || !split || e.button !== 0) return;
    e.preventDefault();
    const bar = e.currentTarget;
    bar.setPointerCapture(e.pointerId);
    const size = (g.dir === "row" ? el.clientWidth : el.clientHeight) * g.span;
    const from = g.dir === "row" ? e.clientX : e.clientY;
    const start = split.weights;
    const pair = start[g.index]! + start[g.index + 1]!;
    const move = (ev: PointerEvent) => {
      const delta = ((g.dir === "row" ? ev.clientX : ev.clientY) - from) / size;
      const first = Math.min(pair - MIN, Math.max(MIN, start[g.index]! + delta));
      const weights = [...start];
      weights[g.index] = first;
      weights[g.index + 1] = pair - first;
      onTree(setWeights(latest.current, g.path, weights));
    };
    const up = () => {
      bar.removeEventListener("pointermove", move);
      bar.removeEventListener("pointerup", up);
      bar.removeEventListener("pointercancel", up);
      onCommit?.();
    };
    bar.addEventListener("pointermove", move);
    bar.addEventListener("pointerup", up);
    bar.addEventListener("pointercancel", up);
  };

  const even = (g: Gutter) => () => {
    const split = splitAt(tree, g.path);
    if (!split) return;
    onTree(setWeights(tree, g.path, split.weights.map(() => 1 / split.weights.length)));
    onCommit?.();
  };

  return (
    <div ref={root} className={cx("split-view", className)}>
      {[...panes]
        // Sorted by name so that no element moves in the document.
        .sort((a, b) => (a.session < b.session ? -1 : 1))
        .map((p) => {
          const full = zoomed === p.session;
          const style: CSSProperties = full
            ? { left: 0, top: 0, width: "100%", height: "100%", zIndex: 3 }
            : { left: `${p.x * 100}%`, top: `${p.y * 100}%`, width: `${p.w * 100}%`, height: `${p.h * 100}%`, visibility: zoomed ? "hidden" : undefined };
          const zone = over?.session === p.session ? over.zone : undefined;
          return (
            <div
              key={p.session}
              className={cx("split-pane", p.x > 0 && "edge-left", p.y > 0 && "edge-top", p.x + p.w < 0.999 && "edge-right", p.y + p.h < 0.999 && "edge-bottom", full && "is-zoomed")}
              style={style}
              onDragOver={(e) => {
                const ok = accept?.(e, p.session);
                if (!ok) return;
                e.preventDefault();
                e.stopPropagation();
                const z = ok === "center" ? "center" : zoneOf(e, e.currentTarget);
                if (over?.session !== p.session || over.zone !== z) setOver({ session: p.session, zone: z });
              }}
              onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as Node | null) && setOver(undefined)}
              onDrop={(e) => {
                const ok = accept?.(e, p.session);
                setOver(undefined);
                if (!ok) return;
                e.preventDefault();
                e.stopPropagation();
                onDropPane?.(e, p.session, ok === "center" ? "center" : zoneOf(e, e.currentTarget));
              }}
            >
              {pane(p)}
              {zone && <div className={cx("drop-zone", `zone-${zone}`)} />}
            </div>
          );
        })}
      {!zoomed &&
        gutters.map((g) => (
          <div
            key={`${g.path.join(".")}:${g.index}`}
            className={cx("gutter", `gutter-${g.dir}`)}
            style={g.dir === "row" ? { left: `${g.x * 100}%`, top: `${g.y * 100}%`, height: `${g.len * 100}%` } : { left: `${g.x * 100}%`, top: `${g.y * 100}%`, width: `${g.len * 100}%` }}
            onPointerDown={drag(g)}
            onDoubleClick={even(g)}
          />
        ))}
    </div>
  );
}
