import { describe, expect, it } from "vitest";
import type { GroupLayout, InstanceRuntime } from "../api/proto.gen";
import { groupOf, inGroup, nextSessionName, restoreSessions, sanitize, sessionGroups, sessionNameProblem, shipGroup } from "./sessions";

const runtime = (...names: string[]) =>
  ({ sessions: names.map((name) => ({ name, windows: 1, attached: false, shipPrUrl: "" })) }) as unknown as InstanceRuntime;
const saved = (groupId: string, ...sessions: string[]) => ({ groupId, sessions, paneCount: sessions.length, layout: "", instanceName: "a", fleetName: "f" }) as GroupLayout;

describe("names", () => {
  it("sanitizes like tmux needs", () => {
    expect(sanitize("a.b:c/d")).toBe("a-b-c-d");
    expect(sanitize("")).toBe("fleet");
  });
  it("finds groups on their boundary", () => {
    expect(groupOf("a", "a~dog")).toBe("dog");
    expect(groupOf("a", "a~dog~12ab")).toBe("dog");
    expect(groupOf("a", "plain")).toBeUndefined();
    expect(inGroup("a", "a~dog-2", "dog")).toBe(false);
    expect(inGroup("a", "a~dog~12ab", "dog")).toBe(true);
  });
});

describe("groups", () => {
  it("lists loose, live and saved groups in that order", () => {
    const g = sessionGroups("a", runtime("a~b", "main", "a~a", "a~a~1234", "other~x"), [saved("zz", "a~zz"), saved("a", "a~a")]);
    expect(g.map((x) => x.id)).toEqual(["main", "a", "b", "zz"]);
    expect(g[1]!.panes).toBe(2);
    expect(g[3]!.dead).toBe(true);
  });
  it("restores the dead only when all are", () => {
    const l = saved("g", "a~g", "a~g~1", "a~g~2");
    expect(restoreSessions("a", "g", [], l)).toEqual(["a~g", "a~g~1", "a~g~2"]);
    expect(restoreSessions("a", "g", ["a~g~2", "a~g", "a~g~9"], l)).toEqual(["a~g", "a~g~2", "a~g~9"]);
    expect(restoreSessions("a", "g", [], undefined)).toEqual(["a~g"]);
  });
  it("names the next ones", () => {
    const g = sessionGroups("a", runtime("a~session-1", "a~session-3", "a~ship"), []);
    expect(nextSessionName(g)).toBe("session-4");
    expect(shipGroup(g)).toBe("ship-2");
    expect(sessionNameProblem("ship", g)).toContain("already exists");
    expect(sessionNameProblem("a~b", g)).toContain("~");
    expect(sessionNameProblem("fine", g)).toBe("");
  });
});
