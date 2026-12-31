// The last calls along a line: when each was, how long it took, whether it failed.
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import type { Call } from "./lib/spans";
import { bounds, sample, ticks } from "./lib/stats";
import { clock, ms, tick } from "../shared/words";
import { cx } from "../shared/kit";

const HEIGHT = 156, TOP = 10, BOTTOM = 20, LEFT = 46, RIGHT = 74;
/** More marks than this are only a black field, and slow. */
export const MOST_MARKS = 500;

export function CallChart({ calls: all, now, p50, p95, onOpen }: { calls: readonly Call[]; now: number; p50?: number; p95?: number; onOpen: (c: Call) => void }) {
  const root = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const [near, setNear] = useState<Call>();
  useLayoutEffect(() => {
    const el = root.current!;
    const look = () => setWidth(el.clientWidth);
    const Observer = el.ownerDocument.defaultView?.ResizeObserver ?? ResizeObserver;
    const observer = new Observer(look);
    observer.observe(el);
    look();
    return () => observer.disconnect();
  }, []);
  const calls = useMemo(() => sample(all, MOST_MARKS), [all]), marks = useMemo(() => [...calls].reverse(), [calls]);
  const steps = ticks(bounds(calls.map((c) => c.duration), Infinity, Math.max(p95 ?? 0, p50 ?? 0)).high, 3);
  const top = steps[steps.length - 1]! || 1;
  const { low: from, high: until } = bounds(calls.map((c) => c.time), now - 60_000, now);
  const plot = Math.max(10, width - LEFT - RIGHT), high = HEIGHT - TOP - BOTTOM;
  const x = (time: number) => LEFT + ((time - from) / (until - from)) * plot;
  const y = (duration: number) => TOP + high - (duration / top) * high;
  // Names of lines that lie close to each other keep a row apart.
  const y95 = p95 === undefined ? 0 : y(p95), y50 = p50 === undefined ? 0 : Math.max(y(p50), p95 === undefined ? 0 : y95 + 13);
  const shift = Math.max(0, y50 - (TOP + high));
  const find = (e: React.MouseEvent) => {
    const box = root.current!.getBoundingClientRect();
    const px = e.clientX - box.left, py = e.clientY - box.top;
    let best: Call | undefined, least = 26;
    for (const c of calls) {
      const far = Math.hypot(x(c.time) - px, y(c.duration) - py);
      if (far < least) [best, least] = [c, far];
    }
    return best;
  };
  return (
    <div ref={root} className={cx("av-d-chart", near && "is-near")} onPointerMove={(e) => setNear(find(e))} onPointerLeave={() => setNear(undefined)}
      onClick={(e) => { const mark = find(e); if (mark) onOpen(mark); }}>
      {width > 0 && (
        <svg width={width} height={HEIGHT} role="img" aria-label={`${all.length} calls between ${clock(from)} and ${clock(until)}; the list beside it has the newest of them`}>
          {steps.map((s) => <g key={s}><line x1={LEFT} x2={LEFT + plot} y1={y(s)} y2={y(s)} className={s ? "av-d-grid" : "av-d-base"} /><text x={LEFT - 8} y={y(s) + 3.5} textAnchor="end">{tick(s)}</text></g>)}
          {p95 !== undefined && <><line x1={LEFT} x2={LEFT + plot} y1={y(p95)} y2={y(p95)} className="av-d-limit" /><text x={LEFT + plot + 6} y={y95 + 3.5 - shift} className="av-d-limit-name">p95 {ms(p95)}</text></>}
          {p50 !== undefined && <><line x1={LEFT} x2={LEFT + plot} y1={y(p50)} y2={y(p50)} className="av-d-limit" /><text x={LEFT + plot + 6} y={y50 + 3.5 - shift} className="av-d-limit-name">p50 {ms(p50)}</text></>}
          <text x={LEFT} y={HEIGHT - 4}>{clock(from).slice(0, 5)}</text>
          <text x={LEFT + plot} y={HEIGHT - 4} textAnchor="end">{clock(until).slice(0, 5)}</text>
          {marks.map((c) => {
            const cx = x(c.time), cy = y(c.duration), on = c === near;
            return c.error
              ? <g key={`${c.trace.id}${c.span.id}`} transform={`translate(${cx} ${cy})`} className={on ? "av-d-fail is-on" : "av-d-fail"}><circle r="7" /><path d="m-3.4-3.4 6.8 6.8m0-6.8-6.8 6.8" /></g>
              : <circle key={`${c.trace.id}${c.span.id}`} cx={cx} cy={cy} r={on ? 5.5 : 4} className="av-d-dot" />;
          })}
        </svg>
      )}
      {near && (
        <div className="av-d-tip" style={{ left: Math.min(Math.max(x(near.time), 90), width - 90), top: y(near.duration), translate: y(near.duration) > 64 ? "-50% calc(-100% - 12px)" : "-50% 14px" }}>
          <b>{ms(near.duration)}</b> <span className="muted">at {clock(near.time)}</span>
          <span>{near.error ? `Failed: ${near.error}` : near.trace.name}</span>
        </div>
      )}
    </div>
  );
}
