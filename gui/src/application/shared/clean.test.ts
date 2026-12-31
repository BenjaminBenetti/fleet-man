import { describe, expect, it } from "vitest";
import { APP, LOGS, TRACES } from "../../../test/application/shop";
import type { App, Trace } from "../model";
import { cleanApp, cleanLogs, cleanText, cleanTraces, CUT } from "./clean";
import { HIDDEN } from "./secrets";

describe("the entrance", () => {
  it("masks every text", () => {
    const app: App = { groups: [], edges: [], nodes: [{ id: "a", name: "a", kind: "service", status: "failing", reason: "password=hunter2 rejected by db", cause: "token=abc" }] };
    const t: Trace = { id: "t", name: "GET /reset?token=hunter2", time: 0, duration: 1, error: true, spans: [{ id: "s", node: "a", kind: "client", name: "GET /x?token=hunter2", start: 0, duration: 1, error: "connect mysql://root:hunter2@db failed", attributes: { "db.password": "hunter2", "url.full": "http://a:hunter2@b/" } }] };
    const all = JSON.stringify([cleanApp(app), cleanTraces([t]), cleanLogs([{ time: 0, node: "a", level: "info", text: "\x1b[31mpassword\x1b[0m=hunter2" }])]);
    expect(all).not.toContain("hunter2");
    expect(all.split(HIDDEN).length).toBeGreaterThan(8);
  });
  it("keeps what it has seen, and what has nothing to hide", () => {
    expect(cleanApp(APP)).toBe(APP);
    expect(cleanTraces(TRACES)).toBe(cleanTraces(TRACES));
    expect(cleanLogs([...LOGS])[3]).toBe(cleanLogs([...LOGS])[3]);
  });
  it("removes terminal escapes before checking span attribute names and values", () => {
    const trace = TRACES[0]!, span = trace.spans[0]!;
    const attributes = { "db.pass\x1b[31mword": "private", message: "tok\x1b[0men=private", "token=private": "abc" };
    const [safe] = cleanTraces([{ ...trace, spans: [{ ...span, attributes }] }]);
    expect(safe!.spans[0]!.attributes).toMatchObject({ "db.password": HIDDEN, message: `token=${HIDDEN}` });
    expect(JSON.stringify(safe)).not.toContain("private");
  });
  it.each(["0123456789abcdef", "eyJhbGciOiJIUzI1NiJ9+/", "3f1a-99bc-token-"])("cuts a line of 1 MB of %s at once, and says so", (part) => {
    const text = part.repeat(1_000_000 / part.length);
    cleanLogs([{ time: 0, node: "a", level: "info", text: `${text} ` }]);
    const start = performance.now(), [l] = cleanLogs([{ time: 0, node: "a", level: "info", text }]);
    expect(performance.now() - start).toBeLessThan(20);
    expect(l!.text.length).toBeLessThanOrEqual(CUT);
    expect(l!.cut).toBe(text.length - CUT);
  });
  it("cuts other texts shorter", () => expect(cleanText("x".repeat(9000))).toHaveLength(2001));
});
