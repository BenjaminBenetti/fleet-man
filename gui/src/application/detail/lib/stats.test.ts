import { describe, expect, it } from "vitest";
import { ticks, sample } from "./stats";

describe("ticks", () => {
  it("are round and reach the end", () => {
    expect(ticks(2480)).toEqual([0, 1000, 2000, 3000]);
    expect(ticks(202)).toEqual([0, 100, 200, 300]);
    expect(ticks(0.7)).toEqual([0, 0.2, 0.4, 0.6, 0.8]);
    expect(ticks(100)).toEqual([0, 25, 50, 75, 100]);
  });
  it("end on nothing and on no number", () => {
    expect(ticks(0)).toEqual([0]);
    expect(ticks(NaN)).toEqual([0]);
    expect(ticks(Infinity)).toEqual([0]);
  });
});

describe("a picture of very many calls", () => {
  const calls = Array.from({ length: 150_000 }, (_, i) => ({ id: i, duration: i === 777 ? 9000 : 10 + (i % 7), ...(i % 10_000 === 5 && { error: "refused" }) }));
  it("has those that failed, the slowest and some of the rest", () => {
    const before = performance.now(), some = sample(calls, 500);
    expect(performance.now() - before).toBeLessThan(400);
    expect(some.length).toBe(500);
    expect(some.filter((c) => "error" in c)).toHaveLength(15);
    expect(some.some((c) => c.id === 777)).toBe(true);
    expect(some.map((c) => c.id)).toEqual([...some.map((c) => c.id)].sort((a, b) => a - b));
  });
  it("is all of them when they are few", () => expect(sample(calls.slice(0, 9), 500)).toHaveLength(9));
});
