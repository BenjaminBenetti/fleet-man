import { expect, test, vi } from "vitest";
import { HOME, viewOf } from "./camera";
import { Flow } from "./flow";
import type { Line } from "./prepare";
import type { Route } from "./routing";

function fixture() {
  const animations = new Set<Animation>();
  function createElement() {
    return {
      className: "", remove: vi.fn(),
      animate(_frames: Keyframe[], { duration }: { duration: number }) {
        const run = {
          pause: vi.fn(), play: vi.fn(), cancel: () => animations.delete(run), currentTime: 0,
          effect: { getComputedTiming: () => ({ progress: Number(run.currentTime) / duration }) },
        } as unknown as Animation;
        animations.add(run);
        return run;
      },
    };
  }
  const host = { ownerDocument: { createElement }, appendChild: (el: HTMLElement) => el };
  return { flow: new Flow(host as unknown as HTMLElement), animations };
}

test("only measured calls move, keep their progress through updates and turns, and rest on demand", () => {
  const { flow, animations } = fixture(), view = viewOf(HOME);
  const line: Line = { id: "request", from: "web", to: "api", source: "traces", edges: [], plumbing: false };
  const points = [{ x: 0, y: 0 }, { x: 2, y: 0 }];
  const routes = new Map<string, Route>([[line.id, { ...line, cells: points, points, rev: 1, bad: 0 }]]);
  const sync = (update: Partial<Line>) => flow.sync([{ ...line, ...update }], routes, view, () => true, () => false);

  for (const source of ["declared", "sockets"] as const) sync({ source, rps: 50 });
  sync({});
  sync({ rps: 0 });
  expect(animations.size).toBe(0);
  sync({ rps: 10 });
  expect(animations.size).toBe(1);
  const first = [...animations][0]!;
  first.currentTime = 750;
  sync({ rps: 11 });
  expect([...animations][0]).toBe(first);
  flow.pause(true);
  expect(first.pause).toHaveBeenCalledOnce();
  flow.pause(false);
  expect(first.play).toHaveBeenCalledOnce();
  flow.hide();
  expect(animations.size).toBe(0);
  sync({ rps: 10 });
  expect([...animations][0]!.currentTime).toBeCloseTo(750);
  flow.clear();
  expect(animations.size).toBe(0);
});

test("the dot limit admits a busier connection without churning on nearly equal rates", () => {
  const { flow, animations } = fixture(), view = viewOf(HOME);
  const points = [{ x: 0, y: 0 }, { x: 2, y: 0 }];
  const lines: Line[] = Array.from({ length: 65 }, (_, i) => ({
    id: String(i), from: String(i), to: "db", source: "traces", edges: [], plumbing: false, rps: 10,
  }));
  const routes = new Map<string, Route>(lines.map((l) => [l.id, { ...l, cells: points, points, rev: 1, bad: 0 }]));
  const sample = (rate: number) => {
    lines.at(-1)!.rps = rate;
    flow.sync(lines, routes, view, () => true, () => false);
  };
  sample(9.9);
  const original = [...animations];
  expect(original).toHaveLength(64);
  for (const rate of [10.1, 9.9, 10.2]) {
    sample(rate);
    expect(original.every((a) => animations.has(a))).toBe(true);
  }
  sample(20);
  expect(animations.size).toBe(64);
  expect(original.filter((a) => animations.has(a))).toHaveLength(63);
  flow.clear();
});
