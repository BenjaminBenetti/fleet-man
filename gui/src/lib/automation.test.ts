import { describe, expect, it } from "vitest";
import { nextFires, oneLineCommand, parseEvents, startedBy, triggerSummary } from "./automation";
import type { FleetSettings, Trigger } from "../api/proto.gen";

describe("nextFires", () => {
  const from = new Date(2026, 10, 30, 8, 30); // a Monday
  it("reads schedules like the daemon", () => {
    expect(nextFires("0 9 * * 1-5", 2, from)).toEqual([new Date(2026, 10, 30, 9, 0), new Date(2026, 11, 1, 9, 0)]);
    expect(nextFires("*/20 8 * * *", 2, from)).toEqual([new Date(2026, 10, 30, 8, 40), new Date(2026, 11, 1, 8, 0)]);
    expect(nextFires("0 0 1 * 7", 2, from)).toEqual([new Date(2026, 11, 1), new Date(2026, 11, 6)]);
  });
  it("leaves what it cannot read to the daemon", () => {
    for (const s of ["", "* * * *", "60 * * * *", "a * * * *", "5-1 * * * *", "*/0 * * * *"]) expect(nextFires(s, 1, from)).toBeUndefined();
  });
});

describe("parseEvents", () => {
  it("splits a log", () => {
    const log = "===== event-20261130_090000_0000.log =====\n# trigger: t\n# type:    bash\n# fired:   2026-11-30T09:00:00Z\n\n# not a header\n{}\n# outcome: 2026-11-30T09:00:01Z a: instance x (Devcontainer)\n\n===== event-2.log =====\n# trigger: t\n# fired:   2026-11-30T10:00:00Z\n\nbody\n";
    const ev = parseEvents(log);
    expect(ev.map((e) => e.at)).toEqual(["2026-11-30T10:00:00Z", "2026-11-30T09:00:00Z"]);
    expect(ev[1]!.payload).toBe("# not a header\n{}");
    expect(ev[1]!.outcomes).toEqual(["2026-11-30T09:00:01Z a: instance x (Devcontainer)"]);
    expect(parseEvents("")).toEqual([]);
  });
});

it("names the other workflows' stages that start a workflow", () => {
  const stages = { go: { start: { workflow: "ship" } }, work: { agent: "ship" } };
  const s = { workflows: [{ name: "plan", stages }, { name: "ship", stages }, { name: "other", stages: {} }] } as unknown as FleetSettings;
  expect(startedBy(s, "ship")).toEqual(['"plan" stage go']);
  expect(startedBy(s, "plan")).toEqual([]);
  expect(startedBy(undefined, "ship")).toEqual([]);
});

it("summarizes triggers", () => {
  const t = (p: Partial<Trigger>) => p as Trigger;
  expect(triggerSummary(t({ type: "", cron: "0 9 * * *" }))).toBe("0 9 * * *");
  expect(triggerSummary(t({ type: "bash" }))).toBe("bash (no schedule)");
  expect(triggerSummary(t({ type: "webhook", webhookName: "pr" }))).toBe("webhook:pr");
});

describe("oneLineCommand", () => {
  it("joins continuations as the shell does", () => {
    const pasted = "codex --model gpt-6.2-astra \\\n  -c 'model_reasoning_effort=\"xhigh\"' \\\r\n  -- '${PROMPT}'";
    expect(oneLineCommand(pasted)).toBe("codex --model gpt-6.2-astra   -c 'model_reasoning_effort=\"xhigh\"'   -- '${PROMPT}'");
    expect(oneLineCommand("a\\\nb")).toBe("ab");
    expect(oneLineCommand("a \\\n\\\n  b")).toBe("a   b");
  });
  it("turns other line breaks into spaces", () => {
    expect(oneLineCommand("cd x\nrun")).toBe("cd x run");
  });
  it("keeps an escaped backslash at a line end", () => {
    expect(oneLineCommand("echo a\\\\\nb")).toBe("echo a\\\\ b");
    expect(oneLineCommand("echo a\\\\\\\nb")).toBe("echo a\\\\b");
  });
});
