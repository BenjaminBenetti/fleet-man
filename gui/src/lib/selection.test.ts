import { describe, expect, it } from "vitest";
import { followed, rowKey, rowsUp, subjectOf, type Selection } from "./selection";

const instance = (fleet: string, instance: string): Selection => ({ kind: "instance", fleet, instance });
const session = (fleet: string, instance: string, group: string): Selection => ({ kind: "session", fleet, instance, group });
const fleet = (fleet: string): Selection => ({ kind: "fleet", fleet });
const desktop = (id: string): Selection => ({ kind: "desktop", fleet: "f", instance: "a", desktop: id });

describe("subjectOf", () => {
  it("is what the panel is of", () => {
    expect(subjectOf("desktop", { fleet: "f", instance: "a", desktop: "d" })).toEqual(desktop("d"));
    expect(subjectOf("group", { fleet: "f", instance: "a", group: "g", grouped: true })).toEqual(session("f", "a", "g"));
    expect(subjectOf("shell", { fleet: "f", instance: "a", n: 1 })).toEqual(instance("f", "a"));
    expect(subjectOf("logs", { fleet: "f", instance: "a" })).toEqual(instance("f", "a"));
    for (const kind of ["fleet", "automation", "workflow", "runs", "triggerLogs"]) expect(subjectOf(kind, { fleet: "f", name: "x" })).toEqual(fleet("f"));
    for (const kind of ["explorer", "inspector", "dashboard", "settings", "local"]) expect(subjectOf(kind, {})).toBeUndefined();
  });
});

describe("followed", () => {
  it("goes to the instance of a panel", () => {
    expect(followed(undefined, session("f", "a", "g"))).toEqual(instance("f", "a"));
    expect(followed(instance("f", "b"), session("f", "a", "g"))).toEqual(instance("f", "a"));
    expect(followed(session("other", "a", "g"), instance("f", "a"))).toEqual(instance("f", "a"));
    expect(followed(fleet("f"), instance("f", "a"))).toEqual(instance("f", "a"));
    expect(followed({ kind: "automation", fleet: "f", list: "agents", name: "a" }, instance("f", "a"))).toEqual(instance("f", "a"));
  });
  it("keeps the row picked within the instance", () => {
    expect(followed(instance("f", "a"), session("f", "a", "g"))).toBeUndefined();
    expect(followed(session("f", "a", "g"), session("f", "a", "g"))).toBeUndefined();
    expect(followed(session("f", "a", "g"), instance("f", "a"))).toBeUndefined();
  });
  it("goes from session to session", () => {
    expect(followed(session("f", "a", "g"), session("f", "a", "h"))).toEqual(session("f", "a", "h"));
    expect(followed({ kind: "new-session", fleet: "f", instance: "a" }, session("f", "a", "h"))).toEqual(session("f", "a", "h"));
  });
  it("moves between terminal and desktop rows even when an id matches", () => {
    const terminal = session("f", "a", "d");
    expect(rowKey(terminal)).not.toBe(rowKey(desktop("d")));
    expect(followed(terminal, desktop("d"))).toEqual(desktop("d"));
    expect(followed(desktop("d"), terminal)).toEqual(terminal);
    expect(followed(desktop("d"), desktop("d"))).toBeUndefined();
    expect(followed(desktop("d"), desktop("e"))).toEqual(desktop("e"));
    expect(rowsUp(desktop("d"))).toEqual([desktop("d"), instance("f", "a"), fleet("f")]);
  });
  it("goes to the fleet of a panel, unless it is in it", () => {
    expect(followed(undefined, fleet("f"))).toEqual(fleet("f"));
    expect(followed(instance("g", "a"), fleet("f"))).toEqual(fleet("f"));
    expect(followed(instance("f", "a"), fleet("f"))).toBeUndefined();
  });
});

describe("rowsUp", () => {
  it("leads from a row to its fleet's", () => {
    expect(rowsUp(session("f", "a", "g"))).toEqual([session("f", "a", "g"), instance("f", "a"), fleet("f")]);
    expect(rowsUp(instance("f", "a"))).toEqual([instance("f", "a"), fleet("f")]);
    expect(rowsUp(fleet("f"))).toEqual([fleet("f")]);
    expect(rowsUp({ kind: "automation", fleet: "f", list: "agents" })).toEqual([{ kind: "automation", fleet: "f", list: "agents" }, fleet("f")]);
  });
});
