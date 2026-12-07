import { describe, expect, it } from "vitest";
import { editorOrigin, stepShare } from "./editor";

describe("stepShare", () => {
  it("is the share of the bytes moved", () => {
    expect(stepShare({ text: "Copying", done: 25, total: 100 })).toBe(0.25);
    expect(stepShare({ text: "Copying", done: 120, total: 100 })).toBe(1);
  });
  it("is nothing for a step without a total", () => {
    expect(stepShare({ text: "Starting VS Code", done: 0, total: 0 })).toBeUndefined();
    expect(stepShare(undefined)).toBeUndefined();
  });
});

describe("editorOrigin", () => {
  it("is the origin of the bridge's loopback page", () => {
    expect(editorOrigin("http://127.0.0.1:41915/tok/?folder=%2Fw")).toBe("http://127.0.0.1:41915");
  });
  it("is nothing for any other page", () => {
    expect(editorOrigin("https://127.0.0.1:41915/")).toBeUndefined();
    expect(editorOrigin("http://example.com:41915/")).toBeUndefined();
    expect(editorOrigin("not a url")).toBeUndefined();
  });
});
