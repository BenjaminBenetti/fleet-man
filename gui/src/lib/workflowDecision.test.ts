import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { parse } from "yaml";
import type { Workflow } from "../api/proto.gen";
import * as wf from "./workflow";

/** Visit requests, built the way the editor's controls build it. */
function authored(): Workflow {
  let w = wf.emptyWorkflow("Visit requests");
  w = wf.addStage(w, "classify", "coordinator");
  w = wf.renameInput(w, "classify", "event", "request");
  for (const id of ["schedule_visit", "ask_for_details"]) {
    w = wf.addStage(w, id, "coordinator");
    w = wf.bind(w, id, "request", wf.PAYLOAD);
  }
  w = wf.setPrompt(w, "classify", "Read the visitor's request and decide what should happen with it.\nBook it only when it gives both an address and a date range.\n");
  w = wf.setPrompt(w, "schedule_visit", "Propose two visit slots inside the visitor's date range and draft a\nconfirmation that repeats the address.\n");
  w = wf.setPrompt(w, "ask_for_details", "Write a short, friendly reply that asks only for what is missing:\nthe address, the dates, or both.\n");
  const { workflow, id } = wf.addDecision(w, "classify");
  w = workflow;
  expect(id).toBe("next_step");
  w = wf.setCase(w, id, "book", { meaning: "The request has an address and a date range we can work with.", to: "schedule_visit" });
  w = wf.setCase(w, id, "clarify", { meaning: "The visitor wants a visit, but the address or the dates are missing.", to: "ask_for_details" });
  w = wf.setCase(w, id, "archive", { meaning: "Spam, an unsubscribe, or nothing we need to act on.", finish: "succeeded" });
  // A case gives its stage the deciding stage's result; name it as the example does.
  w = wf.renameInput(w, "schedule_visit", "classify", "triage");
  w = wf.renameInput(w, "ask_for_details", "classify", "triage");
  return w;
}

/** The YAML example, in the editor's (protojson) form. */
function example(): Workflow {
  const y = parse(readFileSync(new URL("../../../plan/examples/visit-requests.yaml", import.meta.url), "utf8"));
  return wf.normalize({
    name: y.name,
    entryStage: y.entry_stage,
    stages: Object.fromEntries(Object.entries<Record<string, never>>(y.stages).map(([id, s]) => [id, { agent: s.agent, prompt: s.prompt, inputs: s.inputs, returnInputs: s.return_inputs }])) as never,
    decisions: Object.fromEntries(
      Object.entries<{ from: string; field: string; cases: Record<string, Record<string, string>> }>(y.decisions).map(([id, d]) => [id, { from: d.from, field: d.field, cases: Object.fromEntries(Object.entries(d.cases).map(([v, c]) => [v, { meaning: c.meaning, to: c.to, finish: c.finish }])) }]),
    ) as never,
  });
}

describe("decisions in the editor", () => {
  it("builds the non-review example without YAML", () => {
    const w = authored();
    expect(wf.same(w, example())).toBe(true);
    expect(w.stages.classify!.prompt).not.toBe(w.stages.schedule_visit!.prompt);
    expect(w.stages.classify!.agent).toBe(w.stages.schedule_visit!.agent);
    expect(wf.guardsOf(w, "schedule_visit")).toEqual([{ decision: "next_step", cases: ["book"] }]);
    expect(wf.guardsOf(w, "classify")).toEqual([]);
    expect(wf.decisionAfter(w, "classify")).toBe("next_step");
    expect([...wf.ancestors(w, "ask_for_details")].sort()).toEqual(["ask_for_details", "classify"]);
    expect(wf.graphLevels(w)).toEqual([["classify"], ["next_step"], ["ask_for_details", "schedule_visit"]]);
    expect(wf.levels(w)).toEqual([["classify"], ["ask_for_details", "schedule_visit"]]);
    expect(wf.starts(w)).toEqual(["classify"]);
  });

  it("starts a decision blank, with no review cases", () => {
    let w = wf.addStage(wf.emptyWorkflow(), "a", "x");
    const r = wf.addDecision(w, "a");
    w = r.workflow;
    expect(w.decisions[r.id]).toEqual({ from: "a", field: "next_step", cases: {} });
    expect(() => wf.addDecision(w, "a")).toThrow(/already decided/);
    expect(wf.addDecision(wf.addStage(w, "b", "x"), "b").id).toBe("next_step_2");
  });

  it("takes any value the author chooses and refuses bad ones", () => {
    let w = authored();
    w = wf.setCase(w, "next_step", "Rückruf B-2 ✓", { finish: "needs_attention" });
    expect(w.decisions.next_step!.cases["Rückruf B-2 ✓"]!.finish).toBe("needs_attention");
    const d = w.decisions.next_step!;
    expect(wf.caseValueProblem(d, "")).toMatch(/Enter/);
    expect(wf.caseValueProblem(d, " book")).toMatch(/spaces/);
    expect(wf.caseValueProblem(d, "book")).toMatch(/already/);
    expect(wf.caseValueProblem(d, "book", "book")).toBe("");
    expect(wf.caseValueProblem(d, "a\tb")).toMatch(/printable/);
    expect(wf.caseValueProblem(d, "x".repeat(65))).toMatch(/64/);
    expect(() => wf.setCase(w, "next_step", "clarify", { finish: "failed" })).toThrow(/already/);
    expect(() => wf.setCase(w, "next_step", "loop", { returnTo: "classify", maxReturns: 0 })).toThrow(/positive/);
    expect(() => wf.setField(w, "next_step", "bad field")).toThrow(/next_step/);
    expect(wf.setField(w, "next_step", "output.triage.next").decisions.next_step!.field).toBe("triage.next");
  });

  it("goes forward to any later stage, one other decisions lead to too", () => {
    let w = authored();
    w = wf.addStage(w, "confirm", "coordinator");
    w = wf.connect(w, "schedule_visit", "confirm").workflow;
    expect(wf.forwardTargets(w, "next_step")).toEqual(["ask_for_details", "schedule_visit", "confirm"]);
    expect(() => wf.setCase(w, "next_step", "self", { to: "classify" })).toThrow(/cannot follow/);
    const second = wf.addDecision(w, "schedule_visit");
    w = wf.setCase(second.workflow, second.id, "ok", { to: "confirm" });
    expect(wf.forwardTargets(w, "next_step")).toContain("confirm");
    w = wf.setCase(w, "next_step", "more", { to: "confirm" });
    expect(wf.guardsOf(w, "confirm")).toEqual([
      { decision: "next_step", cases: ["more"] },
      { decision: second.id, cases: ["ok"] },
    ]);
    expect(wf.guardText(wf.guardsOf(w, "confirm"))).toBe(`next_step is more, or ${second.id} is ok`);
    // A case may keep or change its own stage.
    w = wf.setCase(w, "next_step", "book", { meaning: "changed", to: "schedule_visit" }, "book");
    expect(w.decisions.next_step!.cases.book!.meaning).toBe("changed");
    expect(wf.setCase(w, "next_step", "reserve", { to: "schedule_visit" }, "book").decisions.next_step!.cases).toHaveProperty("reserve");
  });

  it("goes back a bounded number of times, with feedback when asked", () => {
    let w = authored();
    expect(wf.decisionReturnTargets(w, "next_step")).toEqual(["classify"]);
    w = wf.setCase(w, "next_step", "unsure", { meaning: "look again", returnTo: "classify", maxReturns: 3, onLimit: "failed" }, undefined, true);
    expect(w.decisions.next_step!.cases.unsure).toEqual({ meaning: "look again", to: "", finish: "", returnTo: "classify", maxReturns: 3, onLimit: "failed" });
    expect(w.stages.classify!.returnInputs).toEqual({ classify: "previous.classify.output" });
    expect(wf.strayReturnInputs(w)).toEqual([]);
    expect(wf.strayReturnInputs(wf.removeCase(w, "next_step", "unsure"))).toEqual([{ stage: "classify", name: "classify" }]);
    expect(wf.caseText(w.decisions.next_step!, w.decisions.next_step!.cases.unsure!)).toBe("runs it again, at most 3×, then failed");
  });

  it("follows renames and removals", () => {
    const w = authored();
    let n = wf.renameStage(w, "classify", "triage");
    expect(n.decisions.next_step!.from).toBe("triage");
    n = wf.renameStage(n, "schedule_visit", "book_visit");
    expect(n.decisions.next_step!.cases.book!.to).toBe("book_visit");
    expect(() => wf.renameStage(w, "classify", "next_step")).toThrow(/taken/);
    expect(() => wf.addStage(w, "next_step", "x")).toThrow(/decision/);
    expect(wf.suggestedStageId(w, "next_step")).toBe("next_step_2");
    expect(() => wf.renameDecision(w, "next_step", "classify")).toThrow(/taken/);
    expect(Object.keys(wf.renameDecision(w, "next_step", "route").decisions)).toEqual(["route"]);
    const gone = wf.removeStage(w, "schedule_visit");
    expect(Object.keys(gone.decisions.next_step!.cases).sort()).toEqual(["archive", "clarify"]);
    expect(wf.removeStage(w, "classify").decisions).toEqual({});
    expect(wf.removeDecision(w, "next_step").decisions).toEqual({});
    expect(wf.same(w, wf.setCase(w, "next_step", "archive", { meaning: "other", finish: "succeeded" }, "archive"))).toBe(false);
  });

  it("converts a stage's own routes into the same decision", () => {
    let w = wf.addStage(wf.emptyWorkflow(), "draft", "a");
    w = wf.addStage(w, "check", "b");
    w = wf.connect(w, "draft", "check").workflow;
    w = wf.setRoute(w, "check", "output.verdict", "fine", { finish: "succeeded" });
    w = wf.setRoute(w, "check", "output.verdict", "redo", { returnTo: "draft", maxReturns: 2, onLimit: "needs_attention" });
    const { workflow, id } = wf.convertRoutes(w, "check");
    expect(workflow.stages.check!.routes).toEqual({});
    expect(workflow.stages.check!.switchOn).toBe("");
    expect(workflow.decisions[id]).toEqual({
      from: "check",
      field: "verdict",
      cases: {
        fine: { meaning: "", to: "", finish: "succeeded", returnTo: "", maxReturns: 0, onLimit: "" },
        redo: { meaning: "", to: "", finish: "", returnTo: "draft", maxReturns: 2, onLimit: "needs_attention" },
      },
    });
  });

  it("reads a run's frozen definition, choices and skipped stages", () => {
    const run: wf.Run = {
      id: "r", fleet: "f", workflow: "Visit requests", status: "succeeded", started: "", round: 1,
      definition: {
        name: "Visit requests", entry_stage: "classify",
        stages: { classify: { agent: "coordinator", prompt: "Decide.", inputs: { request: wf.PAYLOAD } }, schedule_visit: { agent: "coordinator", inputs: { triage: "stages.classify.output" } }, ask_for_details: { agent: "coordinator", inputs: { triage: "stages.classify.output" } } },
        decisions: { next_step: { from: "classify", field: "next_step", cases: { book: { meaning: "ready", to: "schedule_visit" }, clarify: { to: "ask_for_details" }, again: { return_to: "classify", max_returns: 2, on_limit: "failed" } } } },
      },
      current: { classify: 0, schedule_visit: 1 },
      visits: [
        { stage: "classify", agent: "coordinator", round: 1, instance: "i1", status: "succeeded", decision: "book" },
        { stage: "schedule_visit", agent: "coordinator", round: 1, instance: "i2", status: "succeeded" },
      ],
      skipped: ["ask_for_details"],
    };
    const w = wf.runWorkflow(run);
    expect(w.stages.classify!.prompt).toBe("Decide.");
    expect(w.decisions.next_step!.cases.again).toEqual({ meaning: "", to: "", finish: "", returnTo: "classify", maxReturns: 2, onLimit: "failed" });
    expect(wf.decided(run)).toEqual({ next_step: "book" });
    expect(wf.stageState(run, "ask_for_details")).toBe("skipped");
    expect(wf.stageState(run, "schedule_visit")).toBe("succeeded");
  });

  it("fills in what an older definition leaves out", () => {
    const w = wf.normalize({ name: "old", entryStage: "a", stages: { a: { agent: "x", inputs: { e: wf.PAYLOAD } } as never } });
    expect(w.decisions).toEqual({});
    expect(w.stages.a!.prompt).toBe("");
  });
});

describe("feedback some returns set", () => {
  // A plan reviewed twice; each review can send it back with its result.
  const twoReviews = (): Workflow =>
    wf.normalize({
      name: "review",
      entryStage: "plan",
      stages: {
        plan: { agent: "w", inputs: { event: wf.PAYLOAD }, returnInputs: { qa: wf.previousRef("qa"), qa2: wf.previousRef("qa2") } },
        build: { agent: "w", inputs: { plan: wf.stageRef("plan") } },
        qa: { agent: "w", inputs: { build: wf.stageRef("build") } },
        qa2: { agent: "w", inputs: { qa: wf.stageRef("qa") } },
      },
      decisions: {
        next_step: { from: "qa", field: "next_step", cases: { issues: { returnTo: "plan", maxReturns: 2, onLimit: "needs_attention" }, pass: { to: "qa2" } } },
        next_step_2: { from: "qa2", field: "next_step", cases: { fail: { returnTo: "plan", maxReturns: 2, onLimit: "needs_attention" }, pass: { finish: "succeeded" } } },
      },
    } as never);

  it("keeps feedback only a later return sets", () => {
    expect(wf.strayReturnInputs(twoReviews())).toEqual([]);
  });

  it("flags feedback no return sets any more", () => {
    expect(wf.strayReturnInputs(wf.removeCase(twoReviews(), "next_step_2", "fail"))).toEqual([{ stage: "plan", name: "qa2" }]);
    const none = wf.removeCase(wf.removeCase(twoReviews(), "next_step_2", "fail"), "next_step", "issues");
    expect(wf.strayReturnInputs(none)).toEqual([
      { stage: "plan", name: "qa" },
      { stage: "plan", name: "qa2" },
    ]);
  });
});

describe("ways back", () => {
  // Plan, build, QA; QA's issues go to a fixer.
  const loop = (): Workflow => {
    let w = wf.normalize({
      name: "loop",
      entryStage: "plan",
      stages: {
        plan: { agent: "w", inputs: { event: wf.PAYLOAD } },
        build: { agent: "w", inputs: { plan: wf.stageRef("plan") } },
        qa: { agent: "w", inputs: { build: wf.stageRef("build") } },
        fix: { agent: "w", inputs: { qa: wf.stageRef("qa") } },
      },
      decisions: { verdict: { from: "qa", field: "next_step", cases: { issues: { to: "fix" }, pass: { finish: "succeeded" } } } },
    } as never);
    w = wf.setBack(w, "fix", "plan");
    return w;
  };

  it("goes back from a stage with no decision, feedback bound", () => {
    const w = loop();
    expect(w.stages.fix!.back).toEqual({ to: "plan", maxReturns: wf.BACK_LIMIT, onLimit: "needs_attention" });
    expect(w.stages.plan!.returnInputs).toEqual({ fix: wf.previousRef("fix") });
    expect(wf.strayReturnInputs(w)).toEqual([]);
    expect(wf.backText("fix", w.stages.fix!.back!)).toBe("goes back to plan every time it is done, at most 3×, then the run ends needs attention");
    const again = wf.setBack(w, "fix", "fix", { maxReturns: 2, onLimit: "continue" });
    expect(again.stages.fix!.back).toEqual({ to: "fix", maxReturns: 2, onLimit: "continue" });
    // The plan's feedback from the fixer is no longer set; the fixer gets its own.
    expect(again.stages.plan!.returnInputs).toEqual({});
    expect(again.stages.fix!.returnInputs).toEqual({ fix: wf.previousRef("fix") });
    expect(wf.backText("fix", again.stages.fix!.back!)).toBe("runs again every time it is done, at most 2×, then the run goes on");
  });

  it("goes only to the stage itself or one before it", () => {
    const w = loop();
    expect(wf.backTargets(w, "fix")).toEqual(["plan", "build", "qa", "fix"]);
    expect(wf.backTargets(w, "build")).toEqual(["plan", "build"]);
    expect(() => wf.setBack(w, "build", "qa")).toThrow(/runs after build/);
    expect(() => wf.setBack(w, "fix", "plan", { maxReturns: 0 })).toThrow(/positive integer/);
    expect(() => wf.setBack(w, "fix", "plan", { onLimit: "later" })).toThrow(/unknown outcome/);
  });

  it("is not for a stage whose result a decision reads", () => {
    const w = loop();
    expect(() => wf.setBack(w, "qa", "plan")).toThrow(/decided by verdict/);
    expect(() => wf.addDecision(w, "fix")).toThrow(/goes back to plan every time/);
  });

  it("follows renames and removals", () => {
    let w = wf.renameStage(loop(), "plan", "design");
    expect(w.stages.fix!.back!.to).toBe("design");
    expect(w.stages.design!.returnInputs).toEqual({ fix: wf.previousRef("fix") });
    w = wf.removeStage(w, "design");
    expect(w.stages.fix!.back).toBeUndefined();
    w = wf.removeBack(wf.setBack(w, "fix", "build"), "fix");
    expect(w.stages.fix!.back).toBeUndefined();
    expect(wf.strayReturnInputs(w)).toEqual([{ stage: "build", name: "fix" }]);
  });

  it("carries through a definition and a run's", () => {
    const w = loop();
    expect(wf.same(wf.normalize(JSON.parse(JSON.stringify(w))), w)).toBe(true);
    const run = wf.runWorkflow({
      definition: { name: "loop", entry_stage: "plan", stages: { plan: { agent: "w" }, fix: { agent: "w", back: { to: "plan", max_returns: 2, on_limit: "continue" } } } },
    } as never);
    expect(run.stages.fix!.back).toEqual({ to: "plan", maxReturns: 2, onLimit: "continue" });
    expect(run.stages.plan!.back).toBeUndefined();
  });
});
