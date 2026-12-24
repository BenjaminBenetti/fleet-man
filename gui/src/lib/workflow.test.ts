import { describe, expect, it } from "vitest";
import type { Workflow } from "../api/proto.gen";
import * as wf from "./workflow";

function review() {
  let w = wf.emptyWorkflow("w");
  w = wf.addStage(w, "summarize", "a");
  w = wf.addStage(w, "code", "b");
  w = wf.addStage(w, "tests", "b");
  w = wf.addStage(w, "combine", "c");
  w = wf.connect(w, "summarize", "code").workflow;
  w = wf.connect(w, "summarize", "tests").workflow;
  w = wf.connect(w, "code", "combine").workflow;
  w = wf.connect(w, "tests", "combine").workflow;
  return w;
}

/** A review as older definitions have it: routes on the deciding stage. */
function legacyReview(w: Workflow, stage: string, returnTo: string, maxReturns: number) {
  let n = wf.setRoute(w, stage, "output.decision", "approve", { finish: "succeeded" });
  n = wf.setRoute(n, stage, "output.decision", "reject", { returnTo, maxReturns, onLimit: "needs_attention" });
  return wf.bind(n, returnTo, wf.inputNameFor(n.stages[returnTo]!, stage), wf.previousRef(stage));
}

describe("workflow edits", () => {
  it("makes the first stage the entry that gets the payload", () => {
    const w = wf.addStage(wf.emptyWorkflow(), "a", "x");
    expect(w.entryStage).toBe("a");
    expect(w.stages.a!.inputs).toEqual({ event: wf.PAYLOAD });
  });
  it("lays stages out by what they read", () => {
    expect(wf.levels(review())).toEqual([["summarize"], ["code", "tests"], ["combine"]]);
  });
  it("starts with every stage that waits for none", () => {
    let w = wf.addStage(wf.addStage(wf.emptyWorkflow(), "a", "x"), "b", "x");
    w = wf.connect(wf.connect(wf.addStage(w, "join", "x"), "a", "join").workflow, "b", "join").workflow;
    expect(wf.starts(w)).toEqual(["a", "b"]);
    expect(wf.starts(wf.emptyWorkflow())).toEqual([]);
  });
  it("offers only downstream stages", () => {
    const w = review();
    expect(wf.connectable(w, "code")).toEqual(["tests", "combine"]);
    expect(wf.connectable(w, "combine")).toEqual([]);
    expect(() => wf.connect(w, "combine", "code")).toThrow(/downstream/);
    expect(() => wf.connect(w, "code", "summarize")).toThrow(/downstream/);
    expect(wf.returnTargets(w, "combine")).toEqual(["summarize", "code", "tests"]);
  });
  it("names inputs after their source and reports existing ones", () => {
    const w = review();
    const r = wf.connect(w, "code", "combine");
    expect(r).toMatchObject({ name: "code", already: true });
    expect(wf.inputNameFor(w.stages.combine!, "code")).toBe("code_2");
  });
  it("keeps editing a stage's own routes", () => {
    const w = legacyReview(review(), "combine", "summarize", 2);
    expect(w.stages.combine!.switchOn).toBe("output.decision");
    expect(w.stages.combine!.routes.reject).toEqual({ finish: "", returnTo: "summarize", maxReturns: 2, onLimit: "needs_attention" });
    expect(w.stages.summarize!.returnInputs).toEqual({ combine: "previous.combine.output" });
    expect(wf.strayReturnInputs(w)).toEqual([]);
    expect(wf.strayReturnInputs(wf.removeRoute(w, "combine", "reject"))).toEqual([{ stage: "summarize", name: "combine" }]);
    expect(() => wf.setRoute(wf.setRoute(w, "combine", "", "ok", { finish: "succeeded" }), "combine", "", "ok", { finish: "failed" })).toThrow(/already/);
    expect(() => wf.setRoute(w, "combine", "", "again", { returnTo: "code", maxReturns: 0, onLimit: "failed" })).toThrow(/positive/);
    expect(() => wf.addDecision(w, "combine")).toThrow(/convert/);
  });
  it("removes a stage with its connections", () => {
    const w = wf.removeStage(legacyReview(review(), "combine", "summarize", 2), "summarize");
    expect(w.entryStage).toBe("code");
    expect(w.stages.code!.inputs).toEqual({});
    expect(w.stages.combine!.routes).toEqual({ approve: { finish: "succeeded", returnTo: "", maxReturns: 0, onLimit: "" } });
  });
  it("renames a stage everywhere", () => {
    const w = wf.renameStage(legacyReview(review(), "combine", "summarize", 2), "summarize", "intro");
    expect(w.entryStage).toBe("intro");
    expect(w.stages.code!.inputs).toEqual({ summarize: "stages.intro.output" });
    expect(w.stages.combine!.routes.reject!.returnTo).toBe("intro");
    expect(wf.renameStage(legacyReview(review(), "combine", "summarize", 2), "combine", "judge").stages.summarize!.returnInputs).toEqual({ combine: "previous.judge.output" });
  });
  it("renames and removes inputs", () => {
    const w = wf.renameInput(review(), "combine", "code", "review");
    expect(w.stages.combine!.inputs).toEqual({ tests: "stages.tests.output", review: "stages.code.output" });
    expect(() => wf.renameInput(w, "combine", "review", "tests")).toThrow(/in use/);
    expect(wf.removeInput(w, "combine", "tests").stages.combine!.inputs).toEqual({ review: "stages.code.output" });
    expect(() => wf.bind(w, "combine", "review", wf.PAYLOAD)).toThrow(/exists/);
  });
  it("suggests stage ids", () => {
    const w = review();
    expect(wf.suggestedStageId(w, "code")).toBe("code_2");
    expect(wf.suggestedStageId(w, "my agent!")).toBe("my_agent_");
    expect(wf.suggestedStageId(w, "1st")).toBe("stage_1st");
    expect(() => wf.addStage(w, "1st", "a")).toThrow(/letters/);
  });
  it("compares without order", () => {
    const w = review();
    const other = { ...w, stages: Object.fromEntries(Object.entries(w.stages).reverse()) };
    expect(wf.same(w, other)).toBe(true);
    expect(wf.same(w, wf.setAgent(w, "code", "z"))).toBe(false);
  });
});

describe("where a workflow's stages run", () => {
  it("shares one instance unless the definition says otherwise", () => {
    expect(wf.emptyWorkflow("w").instancePerStage).toBe(false);
    expect(wf.normalize({ name: "w" }).instancePerStage).toBe(false);
    expect(wf.normalize({ name: "w", instancePerStage: true }).instancePerStage).toBe(true);
    expect(wf.same(review(), { ...review(), instancePerStage: true })).toBe(false);
  });

  it("reads a run's frozen setting and each visit's session", () => {
    const run: wf.Run = { id: "r", fleet: "f", workflow: "w", status: "running", started: "", round: 1, definition: { name: "w", entry_stage: "a", stages: { a: { agent: "x" } }, instance_per_stage: true } };
    expect(wf.runWorkflow(run).instancePerStage).toBe(true);
    expect(wf.runWorkflow({ ...run, definition: { ...run.definition, instance_per_stage: undefined } }).instancePerStage).toBe(false);
    const visit: wf.Visit = { stage: "a", agent: "x", round: 2, instance: "wf-r", status: "running" };
    expect(wf.visitSession(visit)).toBe("agent");
    expect(wf.visitSession({ ...visit, session: "a-2" })).toBe("a-2");
  });

  it("marks only the active visit, and keeps the ids of its questions distinct", () => {
    const visit: wf.Visit = { stage: "review", agent: "a", round: 1, instance: "shared", session: "review-1", status: "running", questions: [{ id: "old", pane: "%2" }] };
    const current = { ...visit, round: 2, session: "review-2", questions: [{ id: "new", pane: "%3" }] };
    const peer = { ...visit, stage: "build", session: "build-2", questions: [] };
    const run: wf.Run = { id: "r", fleet: "f", workflow: "w", round: 2, started: "", definition: { name: "w", entry_stage: "review", stages: {} }, status: "running", visits: [visit, current, peer], current: { review: 1, build: 2 } };
    expect(wf.askingVisit(run, "review")).toBe(current);
    expect(wf.askingVisit(run, "build")).toBeUndefined();
    expect(wf.askingVisit({ ...run, status: "succeeded" }, "review")).toBeUndefined();
    const first = wf.notificationId("r", { stage: "review", round: 2, question_id: "one" });
    expect(first).toBe("r/review/2/question/one");
    expect(wf.notificationId("r", { stage: "review", round: 2, question_id: "two" })).not.toBe(first);
  });
});

describe("notify stages", () => {
  it("adds one that reads the payload when it starts the workflow", () => {
    const w = wf.addNotify(wf.emptyWorkflow("w"), wf.suggestedNotifyId(wf.emptyWorkflow("w")), "PR {{event.number}}");
    expect(w.entryStage).toBe("notify");
    expect(w.stages.notify).toMatchObject({ agent: "", inputs: { event: wf.PAYLOAD }, notify: { message: "PR {{event.number}}" } });
    expect(wf.isNotify(w.stages.notify)).toBe(true);
    expect(wf.suggestedNotifyId(w)).toBe("notify_2");
  });

  it("knows the inputs its message names, and those it lacks", () => {
    expect(wf.placeholders("{{b.x}} and {{ a }} and {{b}} {{ broken")).toEqual(["a", "b"]);
    let w = wf.addNotify(review(), "tell", "{{combine.summary}}");
    expect(wf.messageProblem(w.stages.tell!)).toBe("{{combine}} names no input of this stage");
    w = wf.connect(w, "combine", "tell").workflow;
    expect(wf.messageProblem(w.stages.tell!)).toBe("");
    // Renaming the input renames it in the message.
    w = wf.renameInput(w, "tell", "combine", "result");
    expect(w.stages.tell!.notify!.message).toBe("{{result.summary}}");
    expect(wf.messageProblem({ ...w.stages.tell!, notify: { message: "x".repeat(wf.MAX_MESSAGE + 1) } })).toMatch(/bytes/);
  });

  it("is never decided on, however the decision is made", () => {
    const w = wf.addNotify(review(), "tell");
    expect(() => wf.addDecision(w, "tell")).toThrow(/nothing decides on it/);
    const { workflow, id } = wf.addDecision(w, "combine");
    expect(() => wf.setDecisionFrom(workflow, id, "tell")).toThrow(/tell notifies you/);
    expect(wf.setDecisionFrom(workflow, id, "combine").decisions[id]!.from).toBe("combine");
  });

  it("gets no feedback from a case that goes back to it", () => {
    const w = wf.connect(wf.addStage(wf.connect(wf.addNotify(review(), "tell"), "combine", "tell").workflow, "check", "a"), "tell", "check").workflow;
    const { workflow, id } = wf.addDecision(w, "check");
    const back = wf.setCase(workflow, id, "again", { returnTo: "tell" }, undefined, true);
    expect(back.decisions[id]!.cases.again!.returnTo).toBe("tell");
    expect(back.stages.tell!.returnInputs).toEqual({});
  });

  it("is kept by normalize and a run's definition, and nothing loops back from it", () => {
    const w = wf.addNotify(review(), "tell");
    expect(wf.normalize(w).stages.tell!.notify).toEqual({ message: "" });
    expect(wf.normalize(review()).stages.combine!.notify).toBeUndefined();
    expect(wf.same(w, wf.setMessage(w, "tell", "hi"))).toBe(false);
    expect(wf.returnTargets(wf.connect(w, "combine", "tell").workflow, "tell")).toEqual([]);
    const run: wf.Run = { id: "r", fleet: "f", workflow: "w", status: "running", started: "", round: 1, definition: { name: "w", entry_stage: "tell", stages: { tell: { notify: { message: "hi" }, inputs: { e: wf.PAYLOAD } } } } };
    expect(wf.runWorkflow(run).stages.tell).toMatchObject({ agent: "", notify: { message: "hi" } });
    expect(wf.notificationId("r", { stage: "tell", round: 2 })).toBe("r/tell/2");
  });
});

describe("start stages", () => {
  const starting = () => {
    const w = wf.addStart(review(), "go", "ship");
    return wf.connect(w, "combine", "go").workflow;
  };

  it("adds one that reads the payload when it starts the workflow", () => {
    const w = wf.addStart(wf.emptyWorkflow("w"), wf.suggestedStartId(wf.emptyWorkflow("w")), "ship");
    expect(w.entryStage).toBe("start");
    expect(w.stages.start).toMatchObject({ agent: "", inputs: { event: wf.PAYLOAD }, start: { workflow: "ship" } });
    expect(wf.isStart(w.stages.start)).toBe(true);
    expect(wf.isNotify(w.stages.start)).toBe(false);
    expect([w.stages.start, wf.addNotify(w, "tell").stages.tell, wf.addStage(w, "a", "x").stages.a, undefined].map(wf.isAgentless)).toEqual([true, true, false, false]);
    expect(wf.suggestedStartId(w)).toBe("start_2");
  });

  it("changes what it starts, and only on a start stage", () => {
    const w = starting();
    expect(wf.setStartWorkflow(w, "go", "w").stages.go!.start).toEqual({ workflow: "w", wait: false });
    expect(w.stages.go!.start).toEqual({ workflow: "ship", wait: false });
    expect(() => wf.setStartWorkflow(w, "combine", "ship")).toThrow(/combine starts no workflow/);
    expect(() => wf.setStartWorkflow(w, "gone", "ship")).toThrow(/no longer exists/);
  });

  it("offers the fleet's workflows and the one being edited, and shows a missing one", () => {
    const of = (name: string, target: string) => wf.startOptions(["ship", "w"], name, target);
    expect(of("w", "ship")).toEqual([{ value: "ship", label: "ship" }, { value: "w", label: "w (this workflow)" }]);
    expect(of(" new one ", "ship").at(-1)).toEqual({ value: "new one", label: "new one (this workflow)" });
    expect(of("", "gone")).toEqual([{ value: "gone", label: "gone (missing)" }, { value: "ship", label: "ship" }, { value: "w", label: "w" }]);
    expect(of("w", "")[0]).toEqual({ value: "", label: "Choose a workflow…", disabled: true });
  });

  it("is never decided on, however the decision is made", () => {
    const w = starting();
    expect(() => wf.addDecision(w, "go")).toThrow(/go starts a workflow.*nothing decides on it/);
    const { workflow, id } = wf.addDecision(w, "combine");
    expect(() => wf.setDecisionFrom(workflow, id, "go")).toThrow(/go starts a workflow/);
    expect(wf.undecidable("combine", w.stages.combine)).toBe("");
  });

  it("takes no feedback, however it is given", () => {
    const w = starting();
    expect(() => wf.bind(w, "go", "last", wf.previousRef("combine"))).toThrow(/go starts a workflow, so it takes no feedback/);
    // Going back to it is fine: it starts another run, and reads nothing back.
    const after = wf.connect(wf.addStage(w, "check", "a"), "go", "check").workflow;
    const back = wf.setBack(after, "check", "go");
    expect(back.stages.go!.returnInputs).toEqual({});
    const { workflow, id } = wf.addDecision(after, "check");
    const again = wf.setCase(workflow, id, "again", { returnTo: "go" }, undefined, true);
    expect(again.stages.go!.returnInputs).toEqual({});
  });

  it("has no way back of its own", () => {
    const w = starting();
    expect(wf.backTargets(w, "go")).toEqual([]);
    expect(wf.returnTargets(w, "go")).toEqual([]);
    expect(() => wf.setBack(w, "go", "combine")).toThrow(/go starts a workflow, so it has no way back/);
  });

  it("is kept by normalize and a run's definition", () => {
    const w = starting();
    expect(wf.normalize(w)).toEqual(w);
    expect(wf.normalize({ stages: { go: { start: {} } } } as never).stages.go!.start).toEqual({ workflow: "", wait: false });
    expect(wf.normalize(review()).stages.combine).not.toHaveProperty("start");
    expect(wf.same(w, wf.setStartWorkflow(w, "go", "w"))).toBe(false);
    const run: wf.Run = { id: "r", fleet: "f", workflow: "w", status: "running", started: "", round: 1, definition: { name: "w", entry_stage: "go", stages: { go: { start: { workflow: "ship", wait: false }, inputs: { e: wf.PAYLOAD } }, a: { agent: "x" } } } };
    expect(wf.runWorkflow(run).stages.go).toEqual({ ...wf.newStage(""), inputs: { e: wf.PAYLOAD }, start: { workflow: "ship", wait: false } });
    expect(wf.runWorkflow(run).stages.a).not.toHaveProperty("start");
  });

  it("follows a new workflow's name when it starts itself", () => {
    // Types each name in turn, as the editor's field does.
    const type = (w: Workflow, names: string[], fleet: string[]) => {
      let last = "";
      for (const name of names) ({ workflow: w, last } = wf.renameWorkflow(w, name, fleet, last));
      return w;
    };
    const w = wf.addStart(wf.addStart({ ...review(), name: "a" }, "again", "a"), "other", "ship");
    const targets = (n: Workflow) => [n.name, n.stages.again!.start!.workflow, n.stages.other!.start!.workflow];
    expect(targets(type(w, ["ab", "abc "], ["ship"]))).toEqual(["abc ", "abc", "ship"]);
    // Cleared, and through the name of a workflow the fleet has.
    expect(targets(type(w, ["", " ", "b"], ["ship"]))).toEqual(["b", "b", "ship"]);
    expect(targets(type(w, ["shi", "ship"], ["ship"]))).toEqual(["ship", "shi", "ship"]);
    expect(targets(type(w, ["shi", "ship", "ships"], ["ship"]))).toEqual(["ships", "ships", "ship"]);
    // The fleet's workflow of the old name is the one it starts.
    expect(targets(type(w, ["b"], ["a", "ship"]))).toEqual(["b", "a", "ship"]);
    // One that starts nothing yet stays so.
    expect(type(wf.addStart(wf.emptyWorkflow(), "go"), ["x"], []).stages.go!.start).toEqual({ workflow: "", wait: false });
    expect(w.name).toBe("a");
  });

  it("keeps what it starts when it or an input of it is renamed", () => {
    const w = wf.renameInput(wf.renameStage(starting(), "go", "ship_it"), "ship_it", "combine", "plan");
    expect(w.stages.go).toBeUndefined();
    expect(w.stages.ship_it).toMatchObject({ inputs: { plan: wf.stageRef("combine") }, start: { workflow: "ship" } });
  });

  it("says which run a visit started, once it has", () => {
    const v = { stage: "go", agent: "", round: 1, instance: "", status: "succeeded" } as wf.Visit;
    const r = { definition: { name: "w", entry_stage: "go", stages: { go: { start: { workflow: "ship", wait: true } } } } } as unknown as wf.Run;
    expect(wf.startedRun(r, { ...v, output: { workflow: "ship", run_id: "abc" } })).toEqual({ workflow: "ship", run_id: "abc" });
    for (const output of [undefined, null, "ship", { message: "hi" }, { workflow: "ship" }]) expect(wf.startedRun(r, { ...v, output })).toBeUndefined();
    // One that waits says it before it is done, and then how that run ended.
    expect(wf.startedRun(r, { ...v, status: "running", started_run: "abc" })).toEqual({ workflow: "ship", run_id: "abc" });
    const ended = { workflow: "ship", run_id: "abc", status: "failed", failure: "no", result: { n: 1 } };
    expect(wf.startedRun(r, { ...v, started_run: "abc", output: ended })).toEqual(ended);
  });
});

describe("waiting for a started run", () => {
  const waiting = () => wf.setStartWait(wf.addStart(wf.addStage(wf.emptyWorkflow("w"), "plan", "a"), "go", "ship"), "go", true);

  it("lets a decision read how it ended", () => {
    expect(() => wf.addDecision(wf.setStartWait(waiting(), "go", false), "go")).toThrow(/without waiting/);
    const { workflow, id } = wf.addDecision(waiting(), "go");
    expect(workflow.decisions[id]).toMatchObject({ from: "go", field: "status" });
    expect(() => wf.setStartWait(workflow, "go", false)).toThrow(/remove it first/);
    expect(() => wf.setStartWait(workflow, "plan", true)).toThrow(/starts no workflow/);
  });

  it("goes on waiting when it starts another workflow", () => {
    expect(wf.setStartWorkflow(waiting(), "go", "other").stages.go!.start).toEqual({ workflow: "other", wait: true });
  });
});

describe("what a run returns", () => {
  const returning = () => wf.addReturn(wf.addReturn(wf.addStage(wf.addStage(wf.emptyWorkflow("w"), "plan", "a"), "build", "a"), wf.stageRef("plan")), wf.PAYLOAD);

  it("is named after its stage, and follows it", () => {
    const w = returning();
    expect(w.returns).toEqual({ plan: wf.stageRef("plan"), event: wf.PAYLOAD });
    expect(wf.addReturn(w, wf.stageRef("plan")).returns.plan_2).toBe(wf.stageRef("plan"));
    expect(wf.renameStage(w, "plan", "think").returns.plan).toBe(wf.stageRef("think"));
    expect(wf.removeStage(w, "plan").returns).toEqual({ event: wf.PAYLOAD });
  });

  it("is renamed and removed", () => {
    const w = wf.renameReturn(returning(), "plan", "the_plan");
    expect(w.returns).toEqual({ the_plan: wf.stageRef("plan"), event: wf.PAYLOAD });
    expect(() => wf.renameReturn(w, "the_plan", "event")).toThrow(/already returned/);
    expect(wf.removeReturn(w, "event").returns).toEqual({ the_plan: wf.stageRef("plan") });
  });
});

describe("memory limit", () => {
  it("is typed in GB, blank or 0 for none", () => {
    expect(wf.parseMemoryLimit("")).toBe(0);
    expect(wf.parseMemoryLimit(" 0 ")).toBe(0);
    expect(wf.parseMemoryLimit("12.5")).toBe(12.5);
    expect(wf.parseMemoryLimit("8 GB")).toBe(8);
    for (const bad of ["-1", "lots", "65537", "Infinity"]) expect(wf.parseMemoryLimit(bad)).toMatch(/Enter a number/);
    expect(wf.memoryLimitText(wf.emptyWorkflow("w"))).toBe("");
    expect(wf.memoryLimitText({ ...wf.emptyWorkflow("w"), memoryLimitGb: 4 })).toBe("4");
    expect(wf.normalize({ name: "w" } as never).memoryLimitGb).toBe(0);
  });

  it("is kept by a run's definition, and says when a run waits on it", () => {
    const run: wf.Run = { id: "r", fleet: "f", workflow: "w", status: "running", started: "", round: 1, definition: { name: "w", entry_stage: "a", stages: { a: { agent: "x" } }, memory_limit_gb: 2 } };
    expect(wf.runWorkflow(run).memoryLimitGb).toBe(2);
    const why = "waiting for memory: this workflow's runs use 3 GB of its 2 GB limit";
    const held = { ...run, visits: [{ stage: "a", agent: "x", round: 1, instance: "wf-r", status: "pending", started: "", waiting: why }] } as wf.Run;
    expect(wf.memoryWait(held)).toBe(why);
    expect(wf.memoryWait({ ...held, status: "failed" })).toBe("");
    expect(wf.memoryWait({ ...held, visits: [{ ...held.visits![0]!, waiting: "waiting for the run's instance wf-r" }] })).toBe("");
  });
});

describe("stage timeout", () => {
  it("reads what fleet.ParseStageTimeout reads", () => {
    expect(wf.parseStageTimeout("")).toBe(0);
    expect(wf.parseStageTimeout("0")).toBe(0);
    expect(wf.parseStageTimeout("12h")).toBe(720);
    expect(wf.parseStageTimeout(" 90M ")).toBe(90);
    expect(wf.parseStageTimeout("1h30m")).toBe(90);
    expect(wf.parseStageTimeout("2 h 15")).toBe(135);
    expect(wf.parseStageTimeout("45")).toBe(45);
    expect(wf.parseStageTimeout("720h")).toBe(wf.MAX_STAGE_TIMEOUT_MINUTES);
    for (const bad of ["721h", "h", "1.5h", "-5", "2d", "soon"]) expect(typeof wf.parseStageTimeout(bad)).toBe("string");
  });
  it("shows what it reads back", () => {
    expect(wf.stageTimeoutText(wf.emptyWorkflow("w"))).toBe("");
    for (const [minutes, text] of [[720, "12h"], [90, "1h30m"], [45, "45m"]] as const) {
      expect(wf.stageTimeoutText({ ...wf.emptyWorkflow("w"), stageTimeoutMinutes: minutes })).toBe(text);
      expect(wf.parseStageTimeout(text)).toBe(minutes);
    }
  });
  it("keeps a run's timeout", () => {
    const run = { definition: { name: "w", entry_stage: "a", stages: { a: { agent: "x" } }, stage_timeout_minutes: 90 } } as unknown as wf.Run;
    expect(wf.runWorkflow(run).stageTimeoutMinutes).toBe(90);
  });
});
