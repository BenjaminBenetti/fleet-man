import { describe, expect, it } from "vitest";
import { Bus, changes } from "./bus";

const bus = () => {
  const failed: unknown[] = [];
  return { b: new Bus(["active", "theme"], (e) => failed.push(e)), failed };
};

describe("bus", () => {
  it("tells the listeners and keeps the latest", () => {
    const { b } = bus();
    const got: unknown[] = [];
    const off = b.on("a:x", (v) => got.push(v));
    b.tell("a:x", 1);
    b.tell("b:x", 2);
    off();
    b.tell("a:x", 3);
    expect(got).toEqual([1]);
    expect(b.latest("a:x")).toBe(3);
    expect(b.latest("c:x")).toBeUndefined();
  });

  it("goes on past a listener that throws, and through one that stops itself", () => {
    const { b, failed } = bus();
    const got: string[] = [];
    b.on("active", () => {
      throw new Error("mine");
    });
    const off = b.on("active", () => (got.push("once"), off()));
    b.on("active", () => got.push("last"));
    b.tell("active", 1);
    b.tell("active", 2);
    expect(got).toEqual(["once", "last", "last"]);
    expect(failed).toHaveLength(2);
  });

  it("lets the same function listen twice", () => {
    const { b } = bus();
    let n = 0;
    const fn = () => void n++;
    const off = b.on("a:x", fn);
    b.on("a:x", fn);
    b.tell("a:x", 0);
    off();
    b.tell("a:x", 0);
    expect(n).toBe(3);
  });

  it("only tells what is new", () => {
    const { b } = bus();
    const got: unknown[] = [];
    b.start("active", { fleet: "a" });
    b.on("active", (v) => got.push(v));
    b.tellNew("active", { fleet: "a" });
    b.tellNew("active", { fleet: "b" });
    b.tellNew("active", undefined);
    expect(got).toEqual([{ fleet: "b" }, undefined]);
  });

  it("refuses names that are no signal", () => {
    const { b } = bus();
    for (const name of ["activ", "", ":x", "x:"]) expect(() => b.on(name, () => undefined), name).toThrow("no signal");
    expect(() => b.latest("theme")).not.toThrow();
  });
});

it("finds what changed between maps", () => {
  expect(changes(new Map([["a", 1], ["b", 2], ["c", 3]]), new Map([["a", 1], ["b", 5], ["d", 4]]))).toEqual([
    { key: "b", was: 2, now: 5 },
    { key: "d", was: undefined, now: 4 },
    { key: "c", was: 3, now: undefined },
  ]);
});
