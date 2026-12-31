import { describe, expect, it } from "vitest";
import type { LogLine } from "../../model";
import { LOGS, manyLogs } from "../../../../test/application/shop";
import { cleanLogs } from "../../shared/clean";
import { filterLogs, lastProblem, logsFor, rowsOf, searchParts } from "./logs";

const line = (text: string, more: Partial<LogLine> = {}): LogLine => ({ time: 0, node: "a", level: "info", text, ...more });

describe("lastProblem", () => {
  const error = line("Cannot load the catalogue", { level: "error", previous: true });
  const retry = line("Retrying", { level: "warn", previous: true });
  it("keeps the exception and its stack frames ahead of a retry warning", () => {
    const stack = ["java.lang.OutOfMemoryError: Java heap space", "\tat CatalogReader.reserve(CatalogReader.java:11)"];
    const problem = lastProblem([error, ...stack.map((t) => line(t, { previous: true })), retry], "a");
    expect(problem).toEqual({ ...error, text: [error.text, ...stack].join("\n") });
  });
  it("starts at the failed operation when the entire stack has its severity", () => {
    const stack = ["java.lang.IllegalStateException: missing id", "\tat App.fail(App.java:8)", "Caused by: java.lang.IllegalArgumentException: missing id", "\t... 12 more"];
    const problem = lastProblem([error, ...stack.map((text) => ({ ...error, text })), retry], "a");
    expect(problem).toEqual({ ...error, text: [error.text, ...stack].join("\n") });
  });
  it("keeps a Go panic before its goroutines and a database error before its SQL statement", () => {
    for (const text of [
      ["[79] api@shop ERROR: invalid value", "[79] api@shop STATEMENT:  SELECT 'password=secret'"],
      ["panic: offline", "", "goroutine 1 [running]:", "main.main()", "\t/tmp/app.go:34 +0x338"],
      ["panic: password=abc  ", " \t", "goroutine 1 [running]:", "main.main()  "],
      ["[79] ERROR: column does not exist", "[79] HINT: check the spelling", "[79] STATEMENT: SELECT 'example'"],
    ]) {
      const rows = text.map((s) => line(s, { level: s.trim() ? "error" : "info" }));
      expect(lastProblem([error, ...rows], "a")?.text).toEqual(text.join("\n"));
    }
  });
  it("keeps the reason above blank lines in a Postgres startup diagnostic", () => {
    const text = [
      "Error: Database is uninitialized and superuser password is not specified.",
      "       You must specify POSTGRES_PASSWORD to a non-empty value.",
      "",
      "       You may also use a different authentication method.",
      "",
      '       See PostgreSQL documentation about "trust":',
      "       https://www.postgresql.org/docs/current/auth-trust.html",
    ];
    const rows = text.map((s) => line(s, { level: s ? "error" : "info" }));
    expect(lastProblem(rows, "a")).toEqual({ ...rows[0], text: text.slice(0, 5).join("\n") });
    // A tail that begins at the gap must still start with an error.
    expect(lastProblem(rows.slice(4), "a")?.level).toBe("error");
  });
  it("keeps the most recent run's warning ahead of an earlier run's error", () => {
    const current = line("Degraded", { level: "warn" });
    expect(lastProblem([error, current], "a")).toEqual(current);
    expect(lastProblem([retry, line("Ready")], "a")).toEqual(retry);
  });
  it("limits the preview and keeps other runs, other services and unrelated lines out", () => {
    const frame = line("\tat Later", { previous: true });
    for (const other of [{ ...frame, node: "b" }, { ...frame, previous: false }, line("INFO Listening", { previous: true })]) {
      expect(lastProblem([error, other], "a")).toEqual(error);
    }
    expect(lastProblem([error, ...Array<LogLine>(40).fill(frame)], "a")?.text.split("\n")).toHaveLength(5);
    expect(lastProblem([{ ...error, text: "a".repeat(3000) }], "a")?.text).toHaveLength(2000);
    expect(lastProblem([line("OK"), { ...error, node: "b" }], "a")).toBeUndefined();
  });
});

describe("filterLogs", () => {
  const lines = [line("start", { level: "debug" }), line("Ready"), line("slow", { level: "warn", node: "b" }), line("broke", { level: "error", node: "b", traceId: "t" })];
  const texts = (f: Partial<Parameters<typeof filterLogs>[1]>) => filterLogs(lines, { level: "debug", query: "", ...f }).map((l) => l.text);
  it("takes a level and worse", () => {
    expect(texts({})).toHaveLength(4);
    expect(texts({ level: "info" })).toEqual(["Ready", "slow", "broke"]);
    expect(texts({ level: "error" })).toEqual(["broke"]);
  });
  it("takes several containers together, or one trace", () => {
    expect(logsFor(lines, new Set(["b"])).map((l) => l.text)).toEqual(["slow", "broke"]);
    expect(logsFor(lines, new Set(["a", "b"]))).toHaveLength(4);
    expect(logsFor(lines, new Set())).toEqual([]);
    expect(logsFor(lines, "t").map((l) => l.text)).toEqual(["broke"]);
  });
  it("searches in any case, without the spaces around", () => expect(texts({ query: " READY " })).toEqual(["Ready"]));
  it("matches the original value and the field name", () => {
    const secret = cleanLogs([line("password=hunter2")]);
    expect(filterLogs(secret, { level: "debug", query: "hunter2" })).toEqual(secret);
    expect(filterLogs(secret, { level: "debug", query: "password" })).toHaveLength(1);
  });
  it("finds the lines of the sample's traces", () => {
    const linked = LOGS.find((l) => l.level === "error" && l.traceId)!;
    expect(logsFor(LOGS, linked.traceId!).length).toBeGreaterThan(2);
  });
  it("is quick with 10,000 lines", () => {
    const many = manyLogs(10_000);
    expect(many).toHaveLength(10_000);
    filterLogs(many, { level: "debug", query: "x" });
    const start = performance.now();
    const hits = filterLogs(many, { level: "debug", query: "checkout" });
    expect(performance.now() - start).toBeLessThan(60);
    expect(hits.length).toBeGreaterThan(0);
    expect(hits.length).toBeLessThan(many.length);
    expect(hits.every((l) => /checkout/i.test(l.text))).toBe(true);
  });
});

describe("what a line shows", () => {
  it("removes colour codes and keeps the application's spacing", () => {
    expect(cleanLogs([line("\x1b[32mpassword=abc\x1b[0m \r\n")])[0]!.text).toBe("password=abc \n");
  });
});

describe("searchParts", () => {
  it("marks every hit", () => expect(searchParts("aXbxc", "x")).toEqual([{ text: "a", hit: false }, { text: "X", hit: true }, { text: "b", hit: false }, { text: "x", hit: true }, { text: "c", hit: false }]));
  it("is one piece without a search", () => expect(searchParts("abc", "  ")).toEqual([{ text: "abc", hit: false }]));
  it("marks only the match when lowercasing changes the length of the text", () => {
    expect(searchParts("İstanbul ist", "ist")).toEqual([{ text: "İstanbul ", hit: false }, { text: "ist", hit: true }]);
    expect(searchParts("İxİ", "i")).toEqual([{ text: "İ", hit: true }, { text: "x", hit: false }, { text: "İ", hit: true }]);
  });
});

describe("rowsOf", () => {
  it("counts lines and where they wrap", () => {
    expect(rowsOf("", 10)).toBe(1);
    expect(rowsOf("a\nb", 10)).toBe(2);
    expect(rowsOf("a".repeat(21), 10)).toBe(3);
    expect(rowsOf("\n\n", 10)).toBe(3);
    expect(rowsOf("abc", 0)).toBe(3);
  });
});
