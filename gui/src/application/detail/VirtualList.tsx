// A list that draws only what is in view, for rows of any height. A row's height
// is estimated until it was drawn once; what the user looks at stays in place
// when rows above it change.
import { useImperativeHandle, useLayoutEffect, useMemo, useReducer, useRef, useState } from "react";
import type { KeyboardEventHandler, ReactNode, Ref } from "react";
import { cx } from "../shared/kit";
import { useDetail, type Anchor } from "./context";
import { useKeptFocus } from "./parts";

export interface ListHandle {
  toEnd(): void;
  /** Brings a row to the middle. */
  show(index: number): void;
}

interface Props<T> {
  items: readonly T[];
  keyOf: (item: T) => string | number;
  estimate: (item: T, width: number) => number;
  children: (item: T, index: number) => ReactNode;
  /** Keep the end in view. The user going up asks to stop, going to the end to resume. */
  follow?: boolean;
  onFollow?: (on: boolean) => void;
  /** Come back to where the list was under this name. */
  remember?: string;
  className?: string;
  label: string;
  onKeyDown?: KeyboardEventHandler<HTMLDivElement>;
  ref?: Ref<ListHandle>;
}

const BEYOND = 320;

/** The last row that starts at or before `y`. */
function rowAt(offsets: Float64Array, y: number): number {
  let low = 0, high = Math.max(0, offsets.length - 2);
  while (low < high) {
    const mid = (low + high + 1) >> 1;
    if (offsets[mid]! <= y) low = mid;
    else high = mid - 1;
  }
  return low;
}

export function VirtualList<T>({ items, keyOf, estimate, children, follow, onFollow, remember, className, label, onKeyDown, ref }: Props<T>) {
  const root = useRef<HTMLDivElement>(null);
  const rows = useRef<HTMLDivElement>(null);
  const kept = useKeptFocus(root), places = useDetail().places.rows;
  const [view, setView] = useState({ top: 0, height: 0, width: 0 });
  const [revision, measured] = useReducer((n: number) => n + 1, 0);
  const sizes = useRef({ width: 0, estimate, of: new Map<string | number, number>() });
  const anchor = useRef<Anchor | undefined>(remember ? places.get(remember) : undefined);
  const last = useRef(0);

  useLayoutEffect(() => {
    const el = root.current!;
    const look = () => {
      const { clientWidth: width, clientHeight: height, scrollTop: top } = el;
      if (width && height) setView((v) => v.height === height && v.width === width ? v : { top, height, width });
    };
    const Observer = el.ownerDocument.defaultView?.ResizeObserver ?? ResizeObserver;
    const observer = new Observer(look);
    observer.observe(el);
    look();
    return () => {
      observer.disconnect();
      if (remember) {
        if (anchor.current) places.set(remember, anchor.current);
        else places.delete(remember);
      }
    };
  }, []);

  const offsets = useMemo(() => {
    const s = sizes.current;
    if (s.width !== view.width || s.estimate !== estimate || s.of.size > 2 * items.length + 2000) sizes.current = { width: view.width, estimate, of: new Map() };
    const of = sizes.current.of;
    const out = new Float64Array(items.length + 1);
    items.forEach((item, i) => {
      const key = keyOf(item);
      let size = of.get(key);
      if (size === undefined) of.set(key, (size = estimate(item, view.width)));
      out[i + 1] = out[i]! + size;
    });
    return out;
  }, [items, view.width, revision, keyOf, estimate]);
  const total = offsets[items.length]!;

  const scroll = (y: number) => {
    const el = root.current!;
    el.scrollTop = y;
    last.current = el.scrollTop;
    if (el.scrollTop !== view.top) setView((v) => ({ ...v, top: el.scrollTop }));
  };

  // Rows that were drawn have a real height.
  useLayoutEffect(() => {
    if (!view.width) return;
    const of = sizes.current.of;
    let changed = false;
    for (const el of rows.current!.children as Iterable<HTMLElement>) {
      const item = items[Number(el.dataset["index"])];
      if (item === undefined || !el.offsetHeight) continue;
      const key = keyOf(item);
      if (of.get(key) === el.offsetHeight) continue;
      of.set(key, el.offsetHeight);
      changed = true;
    }
    if (changed) measured();
  });

  useLayoutEffect(() => {
    const el = root.current!;
    if (!view.height || !el.clientHeight) return;
    if (follow) return scroll(el.scrollHeight);
    const at = anchor.current;
    if (!at) return;
    const index = items.findIndex((item) => keyOf(item) === at.key);
    if (index >= 0 && Math.abs(offsets[index]! + at.within - el.scrollTop) > 1) scroll(offsets[index]! + at.within);
  }, [offsets, follow, view.height]);

  const onScroll = () => {
    const el = root.current!;
    if (!el.clientHeight) return;
    const top = el.scrollTop, up = top < last.current - 1, end = el.scrollHeight - top - el.clientHeight < 6;
    last.current = top;
    const first = rowAt(offsets, top);
    // At the very top new rows push the old ones down.
    anchor.current = top < 2 || !items.length ? undefined : { key: keyOf(items[first]!), within: top - offsets[first]! };
    setView((v) => (v.top === top ? v : { ...v, top }));
    if (follow && up && !end) onFollow?.(false);
    else if (!follow && end && !up) onFollow?.(true);
  };

  const latest = useRef({ offsets, scroll, items });
  latest.current = { offsets, scroll, items };
  useImperativeHandle(ref, () => ({
    toEnd: () => latest.current.scroll(root.current!.scrollHeight),
    show: (index) => {
      const go = () => {
        if (!root.current?.isConnected || !root.current.clientHeight) return;
        const { offsets: o, scroll: to, items: current } = latest.current;
        if (index < 0 || index >= o.length - 1) return;
        // A long span inspector can exceed the viewport. Keep the heading
        // and first attribute in view instead of centring a wall of text.
        const y = Math.max(0, Math.min(o[index]!, (o[index]! + o[index + 1]! - root.current.clientHeight) / 2));
        to(y);
        const first = rowAt(o, root.current!.scrollTop);
        if (current[first] !== undefined) anchor.current = { key: keyOf(current[first]!), within: root.current!.scrollTop - o[first]! };
      };
      go();
      // Once more when the rows around it have their real heights.
      root.current?.ownerDocument.defaultView?.requestAnimationFrame(go);
    },
  }), [items, keyOf]);

  const from = rowAt(offsets, view.top - BEYOND);
  const to = Math.min(items.length, rowAt(offsets, view.top + view.height + BEYOND) + 1);
  return (
    <div ref={root} {...kept} className={cx("av-d-list", className)} role="group" aria-label={label} tabIndex={0} onScroll={onScroll} onWheel={(e) => follow && e.deltaY < 0 && root.current!.scrollTop > 0 && onFollow?.(false)} onKeyDown={onKeyDown}>
      <div className="av-d-list-all" style={{ height: total }}>
        <div ref={rows} style={{ transform: `translateY(${offsets[from] ?? 0}px)` }}>
          {items.slice(from, to).map((item, i) => <div key={keyOf(item)} data-index={from + i}>{children(item, from + i)}</div>)}
        </div>
      </div>
    </div>
  );
}
