// The map and the detail share the panel: side by side when it is wide, one
// above the other when it is narrow, the detail alone in a sidebar. The map
// keeps its element, so it never starts again.
import { useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { cx } from "../shared/kit";
import { useKeptFocus } from "./parts";
import { placeFor, sizeFor, type Mode } from "./lib/place";

const SHARE = { beside: 0.4, below: 0.54 };

export interface BesideProps {
  map: (covered: boolean) => ReactNode;
  open: boolean;
  /** The detail has the whole panel. */
  expanded: boolean;
  children: (mode: Mode) => ReactNode;
}

export function Beside({ map, open, expanded, children }: BesideProps) {
  const root = useRef<HTMLDivElement>(null);
  const kept = useKeptFocus(root);
  const [size, setSize] = useState({ width: 0, height: 0 });
  const [share, setShare] = useState(SHARE);
  useLayoutEffect(() => {
    const el = root.current!;
    const look = () => {
      const { clientWidth: width, clientHeight: height } = el;
      if (width && height) setSize((s) => s.width === width && s.height === height ? s : { width, height });
    };
    const Observer = el.ownerDocument.defaultView?.ResizeObserver ?? ResizeObserver;
    const observer = new Observer(look);
    observer.observe(el);
    look();
    return () => observer.disconnect();
  }, []);
  // What has the keyboard goes behind the details: the keyboard moves over with
  // them, in the same step. An element that is inert takes no keys, and hands none on.
  const under = useRef<HTMLDivElement>(null), side = useRef<HTMLDivElement>(null);
  const mode = placeFor(size.width, size.height);
  const alone = mode === "cover" || expanded;
  useLayoutEffect(() => {
    if (!open || !alone || !side.current) return;
    const at = root.current!.ownerDocument.activeElement;
    if (!at || at === at.ownerDocument.body || at === root.current || under.current!.contains(at)) side.current.querySelector<HTMLElement>(".av-detail")?.focus({ preventScroll: true });
  }, [open, alone, !!size.width]);
  const across = mode === "beside";
  const whole = across ? size.width : size.height;
  const px = mode === "cover" ? 0 : sizeFor(mode, whole, share[mode]);
  const set = (to: number) => mode !== "cover" && setShare((s) => ({ ...s, [mode]: Math.min(1, Math.max(0, to / whole)) }));
  const drag = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    const bar = e.currentTarget, from = across ? e.clientX : e.clientY;
    bar.setPointerCapture(e.pointerId);
    const move = (ev: PointerEvent) => set(px + from - (across ? ev.clientX : ev.clientY));
    const up = () => {
      for (const t of ["pointerup", "pointercancel", "lostpointercapture"] as const) bar.removeEventListener(t, up);
      bar.removeEventListener("pointermove", move);
    };
    bar.addEventListener("pointermove", move);
    for (const t of ["pointerup", "pointercancel", "lostpointercapture"] as const) bar.addEventListener(t, up);
  };
  // A double click on the map can put the second click on a newly opened
  // action. Suppress only a repeat at that point, leaving the controls usable.
  const opening = useRef<{ x: number; y: number; time: number }>(undefined);
  return (
    <div ref={root} {...kept} tabIndex={-1} className={cx("av-beside", `is-${mode}`, open && "is-open", open && alone && "is-alone")} style={{ "--av-size": `${px}px` } as CSSProperties}>
      <div ref={under} className="av-d-map" inert={open && alone} onPointerDownCapture={(e) => {
        if (!open) opening.current = { x: e.clientX, y: e.clientY, time: e.timeStamp };
      }}>{map(open && alone)}</div>
      {open && !alone && (
        <div className="av-d-gutter" role="separator" tabIndex={0} aria-label="Size of the details" aria-orientation={across ? "vertical" : "horizontal"} aria-valuenow={Math.round((px / (whole || 1)) * 100)}
          onPointerDown={drag} onDoubleClick={() => setShare(SHARE)}
          onKeyDown={(e) => {
            const step = { ArrowLeft: 24, ArrowUp: 24, ArrowRight: -24, ArrowDown: -24 }[e.key];
            if (!step) return;
            e.preventDefault();
            set(px + step);
          }} />
      )}
      {open && size.width > 0 && <div ref={side} className="av-d-side" onClickCapture={(e) => {
        const first = opening.current;
        opening.current = undefined;
        if (first && e.detail && e.timeStamp - first.time < 400 && Math.hypot(e.clientX - first.x, e.clientY - first.y) < 5) {
          e.preventDefault();
          e.stopPropagation();
        }
      }}>{children(mode)}</div>}
    </div>
  );
}
