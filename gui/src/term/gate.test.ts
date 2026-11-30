import { beforeEach, describe, expect, it } from "vitest";
import { Gate } from "./gate";

let out: string[] = [];
let note = "";
let gate: Gate;
beforeEach(() => {
  out = [];
  note = "";
  gate = new Gate((d) => out.push(d), (t) => (note = t));
});

describe("gate", () => {
  it("lets what is typed wait behind what is on its way", () => {
    gate.send("a");
    const h = gate.hold("Attaching…");
    expect(note).toBe("Attaching…");
    gate.send("b");
    gate.send("\r");
    expect(out).toEqual(["a"]);
    h.send("IMAGE");
    h.release();
    expect(out).toEqual(["a", "IMAGE", "b", "\r"]);
    expect(note).toBe("");
  });
  it("keeps the order over two waits", () => {
    const first = gate.hold("");
    gate.send("x");
    const second = gate.hold("Attaching…");
    first.release();
    expect(out).toEqual([]);
    second.send("IMAGE");
    second.release();
    expect(out).toEqual(["IMAGE", "x"]);
  });
  it("stops on Escape, which goes no further", () => {
    const h = gate.hold("Attaching…");
    gate.send("x");
    gate.send("\x1b");
    expect(h.cancelled).toBe(true);
    h.send("IMAGE");
    h.release();
    gate.send("y");
    expect(out).toEqual(["x", "y"]);
  });
  it("passes Ctrl+C on", () => {
    const h = gate.hold("Attaching…");
    gate.send("\x03");
    expect([out, h.cancelled, note]).toEqual([["\x03"], true, ""]);
  });
  it("does not stop a short wait", () => {
    const h = gate.hold("");
    gate.send("\x1b");
    h.send("\x16");
    h.release();
    expect(out).toEqual(["\x16", "\x1b"]);
  });
});
