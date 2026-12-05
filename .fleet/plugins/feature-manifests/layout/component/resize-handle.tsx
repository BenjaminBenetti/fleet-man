// A border to drag between a column and what is beside it. While it moves it
// sizes the column through a CSS variable, without re-rendering the pane, and
// it keeps the width once the drag ends. Arrow keys, Home and End move it too;
// a double-click puts it back.
import { useState } from "react";
import type { KeyboardEvent, PointerEvent as ReactPointerEvent } from "react";
import { cx } from "fleet";

// ===========================================
// Types
// ===========================================

interface Props {
  /** The element the column is of: widths are measured from its left edge, and a drag sets `cssVar` on it. */
  container: { readonly current: HTMLElement | null };
  /** The CSS variable on `container` that holds the column's width. */
  cssVar: string;
  /** The column's width as kept, in px. */
  width: number;
  /** The width a double-click puts back, in px. */
  initial: number;
  /** How far one arrow key moves the border, in px. */
  step: number;
  /**
   * A wanted width, kept within what a container this wide allows.
   * @param width The wanted width, in px.
   * @param total The container's width, in px.
   * @returns The width to use, in px.
   */
  clamp(width: number, total: number): number;
  /**
   * Keeps a new width: at a drag's end, on a key, or on a double-click.
   * @param width The new width, in px.
   */
  onWidth(width: number): void;
  /** Its name for a screen reader. */
  label: string;
}

// ===========================================
// Component
// ===========================================

/**
 * The draggable border on a column's right edge.
 * @param props The container, its CSS variable, the width and its bounds, and where a new width goes.
 * @returns A vertical separator, positioned by the stylesheet.
 */
export function ResizeHandle({ container, cssVar, width, initial, step, clamp, onWidth, label }: Props) {
  const [dragging, setDragging] = useState(false);

  /**
   * Starts a drag: the border follows the pointer until it is let go.
   * @param e The press on the border.
   */
  const down = (e: ReactPointerEvent<HTMLDivElement>) => {
    const box = container.current;
    if (!box || e.button !== 0) return;
    e.preventDefault();
    const bar = e.currentTarget;
    bar.setPointerCapture(e.pointerId);
    const { left, width: total } = box.getBoundingClientRect();
    const own = bar.getBoundingClientRect();
    // Where on the border it was grabbed, so the border does not jump to the pointer.
    const grab = e.clientX - (own.left + own.width / 2);
    let last: number | undefined;
    setDragging(true);

    /**
     * Moves the border with the pointer.
     * @param ev The pointer's move.
     */
    const move = (ev: PointerEvent) => {
      last = clamp(ev.clientX - grab - left, total);
      box.style.setProperty(cssVar, `${last}px`);
    };

    /** Ends the drag and keeps where it ended. */
    const up = () => {
      bar.removeEventListener("pointermove", move);
      bar.removeEventListener("pointerup", up);
      bar.removeEventListener("pointercancel", up);
      setDragging(false);
      if (last !== undefined) onWidth(last);
    };

    bar.addEventListener("pointermove", move);
    bar.addEventListener("pointerup", up);
    bar.addEventListener("pointercancel", up);
  };

  /**
   * Moves the border by a step with the arrow keys, or to its bounds with Home and End.
   * @param e The key pressed on the focused border.
   */
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    const total = container.current?.getBoundingClientRect().width;
    if (total === undefined) return;
    const now = clamp(width, total);
    const moves: Partial<Record<string, number>> = { ArrowLeft: now - step, ArrowRight: now + step, Home: 0, End: Infinity };
    const to = moves[e.key];
    if (to === undefined) return;
    e.preventDefault();
    onWidth(clamp(to, total));
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuenow={Math.round(width)}
      tabIndex={0}
      className={cx("fm-resize", dragging && "is-dragging")}
      onPointerDown={down}
      onKeyDown={key}
      onDoubleClick={() => onWidth(initial)}
    />
  );
}
