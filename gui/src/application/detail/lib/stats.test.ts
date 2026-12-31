import { describe, expect, it } from "vitest";
import { demand, percentile, ticks, sample } from "./stats";

describe("percentile", () => {
  it("is a value that was measured", () => {
    const values = Array.from({ length: 100 }, (_, i) => 100 - i);
    expect(percentile(values, 0.5)).toBe(50);
    expect(percentile(values, 0.95)).toBe(95);
    expect(percentile([3, 1, 2], 0.5)).toBe(2);
    expect(percentile([7], 0.95)).toBe(7);
    expect(percentile([1, 2], 0)).toBe(1);
  });
  it("is unknown without values", () => expect(percentile([], 0.5)).toBeUndefined());
  it("leaves the values as they were", () => {
    const values = [3, 1, 2];
    percentile(values, 0.5);
    expect(values).toEqual([3, 1, 2]);
  });
});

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

describe("demand", () => {
  it("adds rates and weighs failures by them", () => expect(demand([{ rps: 9, errors: 0 }, { rps: 1, errors: 0.5 }, {}])).toEqual({ rps: 10, errors: 0.05 }));
  it("is unknown when no line has a rate", () => expect(demand([{}, {}])).toBeUndefined());
  it("has no failures without calls", () => expect(demand([{ rps: 0, errors: 0 }])).toEqual({ rps: 0, errors: 0 }));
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
