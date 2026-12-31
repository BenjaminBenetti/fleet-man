import { describe, expect, it } from "vitest";
import { APP, LOGS, TRACES } from "../../../test/application/shop";
import type { App, Trace } from "../model";
import { cleanApp, cleanLogs, cleanText, cleanTraces, CUT } from "./clean";

describe("the entrance", () => {
  it("preserves passwords, URLs, statements and failure details", () => {
    const app: App = { groups: [], edges: [], nodes: [{ id: "a", name: "a", kind: "service", status: "failing", reason: "Health check failing: password=hunter2 rejected by db", cause: "token=abc" }] };
    const t: Trace = { id: "t", name: "GET /reset?token=hunter2", time: 0, duration: 1, error: true, spans: [{ id: "s", node: "a", kind: "client", name: "GET /x?token=hunter2", start: 0, duration: 1, error: "connect mysql://root:hunter2@db failed", attributes: { "db.password": "hunter2", "url.full": "http://a:hunter2@b/path?token=AbC#part", "db.statement": "SELECT 'hunter2'" } }] };
    expect(cleanApp(app)).toEqual(app);
    expect(cleanTraces([t])).toEqual([t]);
    const logs = cleanLogs([{ time: 0, node: "a", level: "info", text: "\x1b[31mpassword\x1b[0m=hunter2" }]);
    expect(logs[0]!.text).toBe("password=hunter2");
  });
  it("reuses unchanged objects", () => {
    expect(cleanApp(APP)).toBe(APP);
    expect(cleanTraces(TRACES)).toBe(cleanTraces(TRACES));
    expect(cleanLogs([...LOGS])[3]).toBe(cleanLogs([...LOGS])[3]);
  });
  it("removes escapes and control characters from span attribute names and values", () => {
    const trace = TRACES[0]!, span = trace.spans[0]!;
    const attributes = { "db.pass\x1b[31mword": "private", message: "tok\x1b[0men=pri\u202evate\x00", "token=private": "abc" };
    const [safe] = cleanTraces([{ ...trace, spans: [{ ...span, attributes }] }]);
    expect(safe!.spans[0]!.attributes).toEqual({ "db.password": "private", message: "token=private", "token=private": "abc" });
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
