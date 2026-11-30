import { describe, expect, it } from "vitest";
import { acknowledge, adopt, changedFields, patchOf, type ItemState } from "./itemForm";

interface T {
  name: string;
  cron: string;
  regex: string;
  disabled: boolean;
  agents: string[];
}

const stored: T = { name: "nightly", cron: "0 9 * * *", regex: "", disabled: false, agents: ["a"] };
const open = (): ItemState<T> => ({ value: stored, clean: stored, base: stored });
const type = (s: ItemState<T>, p: Partial<T>): ItemState<T> => ({ ...s, value: { ...s.value, ...p } });

describe("item form", () => {
  it("saves only what the form changed", () => {
    const s = type(open(), { cron: "0 3 * * *", name: "nigh" });
    expect(patchOf(s)).toEqual({ cron: "0 3 * * *", name: "nigh" });
    expect(patchOf(s, ["name"])).toEqual({ cron: "0 3 * * *" });
  });
  it("shows others' changes except where the user has one", () => {
    const s = adopt(type(open(), { cron: "0 3" }), { ...stored, cron: "1 1 * * *", disabled: true, agents: ["a", "b"] });
    expect(s.value).toEqual({ ...stored, cron: "0 3", disabled: true, agents: ["a", "b"] });
    expect(patchOf(s)).toEqual({ cron: "0 3" });
    expect(changedFields(s)).toEqual(["cron"]);
  });
  it("keeps what was typed when the daemon spells it differently", () => {
    let s = type(open(), { cron: " 0 3 * * * " });
    s = acknowledge(s, patchOf(s), { ...stored, cron: "0 3 * * *" });
    expect(changedFields(s)).toEqual([]);
    s = adopt(s, { ...stored, cron: "0 3 * * *" });
    expect(s.value.cron).toBe(" 0 3 * * * ");
    s = adopt(s, { ...stored, cron: "5 5 * * *" });
    expect(s.value.cron).toBe("5 5 * * *");
  });
  it("keeps typing that went on during a save", () => {
    let s = type(open(), { cron: "0 3" });
    const sent = patchOf(s);
    s = type(s, { cron: "0 3 * * *" });
    s = acknowledge(s, sent, { ...stored, cron: "0 3" });
    expect(s.value.cron).toBe("0 3 * * *");
    expect(patchOf(s)).toEqual({ cron: "0 3 * * *" });
  });
  it("keeps values the daemon drops, and sends them again", () => {
    let s = type(open(), { regex: "push" });
    s = acknowledge(s, patchOf(s), { ...stored, regex: "" });
    s = adopt(s, { ...stored, regex: "" });
    expect(s.value.regex).toBe("push");
    expect(patchOf(type(s, { disabled: true }))).toEqual({ regex: "push", disabled: true });
  });
  it("keeps values a save of other fields drops", () => {
    const had = { ...stored, regex: "push" };
    let s: ItemState<T> = { value: had, clean: had, base: had };
    s = type(s, { cron: "1 1 * * *" });
    s = acknowledge(s, patchOf(s), { ...had, cron: "1 1 * * *", regex: "" });
    expect(s.value.regex).toBe("push");
  });
  it("shows what others changed before a save", () => {
    let s = type(open(), { cron: "1 1 * * *" });
    s = acknowledge(s, patchOf(s), { ...stored, cron: "1 1 * * *", regex: "theirs", agents: ["b"] });
    expect(s.value).toEqual({ ...stored, cron: "1 1 * * *", regex: "theirs", agents: ["b"] });
    expect(patchOf(s)).toEqual({});
  });
  it("loads stored values the form spells differently", () => {
    const load = (v: T) => ({ ...v, regex: v.regex || ".*" });
    let s: ItemState<T> = { value: load(stored), clean: load(stored), base: stored };
    expect(changedFields(s)).toEqual([]);
    s = adopt(s, { ...stored, disabled: true }, load);
    expect(s.value.regex).toBe(".*");
  });
});
