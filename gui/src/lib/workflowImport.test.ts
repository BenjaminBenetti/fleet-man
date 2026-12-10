import { describe, expect, it } from "vitest";
import type { Agent, Trigger } from "../api/proto.gen";
import * as wf from "./workflow";
import { ADD, agentStatus, choices, exportFileName, freeName, initialPicks, problems, ready, summary, type AgentPlan, type Here, type ImportPlan } from "./workflowImport";

const trigger = (p: Partial<Trigger>): Trigger => ({ name: "", type: "schedule", agentNames: [], prompt: "", cron: "", webhookName: "", filterType: "", regex: "", jsonPath: "", jsonValue: "", disabled: false, script: "", workflow: "", ...p });
const agent = (p: Partial<Agent>): Agent => ({ name: "", command: "true", systemPrompt: "", backend: "BACKEND_TYPE_DEVCONTAINER", kubeCluster: "", ...p }) as Agent;

/** A file whose reader is new here, whose writer the fleet has, whose
 * checker it lacks, with a new trigger, one the fleet has and a bash one. */
const plan: ImportPlan = {
  text: "kind: fleet-workflow\n",
  workflow: wf.normalize({ name: "triage", entryStage: "read" }),
  taken: false,
  agents: [
    { name: "reader", agent: agent({ name: "reader" }), stages: ["read"], same: "", named: false, differs: [], choice: { create: "reader" } },
    { name: "writer", agent: agent({ name: "writer" }), stages: ["write"], same: "", named: true, differs: ["system prompt"], choice: { use: "writer" } },
    { name: "checker", agent: null, stages: ["check"], same: "", named: false, differs: [], choice: {} },
  ],
  triggers: [
    { trigger: trigger({ name: "nightly", cron: "0 2 * * *" }), same: "", taken: false, choice: { add: true } },
    { trigger: trigger({ name: "hourly", cron: "0 * * * *" }), same: "hourly", taken: false, choice: { add: false } },
    { trigger: trigger({ name: "queue", type: "bash", cron: "*/5 * * * *", script: "test -s q" }), same: "", taken: false, choice: { add: true, paused: true } },
  ],
};
const here: Here = { workflows: ["other"], agents: ["writer", "mine"], triggers: ["hourly"], pending: [] };

describe("workflow import", () => {
  it("starts with the plan's choices, offering free names", () => {
    const k = initialPicks(plan, here.agents, here.triggers);
    expect(k.name).toBe("triage");
    expect(k.agents).toEqual({ reader: { run: ADD, create: "reader" }, writer: { run: "writer", create: "writer-2" }, checker: { run: "", create: "checker" } });
    expect(k.triggers).toEqual({ nightly: { how: "add", name: "nightly" }, hourly: { how: "skip", name: "hourly-2" }, queue: { how: "paused", name: "queue" } });
  });

  it("asks for an agent the file lacks, and refuses names that are taken", () => {
    const k = initialPicks(plan, here.agents, here.triggers);
    let x = problems(plan, k, here);
    expect(x.agents).toEqual({ checker: "Choose one of your agents to run check" });
    expect(ready(x)).toBe(false);

    k.agents.checker!.run = "mine";
    expect(ready(problems(plan, k, here))).toBe(true);

    k.name = "other";
    k.agents.reader!.create = "writer";
    k.triggers.hourly = { how: "add", name: "hourly" };
    k.triggers.queue = { how: "add", name: "nightly" };
    x = problems(plan, k, { ...here, pending: ["nightly"] });
    expect(x.name).toBe('This fleet has a workflow named "other": replace it, or choose another name');
    expect(x.agents.reader).toBe('You have an agent named "writer": choose another name, or run its stages with yours');
    expect(x.triggers).toEqual({ hourly: 'You have a trigger named "hourly": choose another name', nightly: 'Two triggers would be named "nightly"', queue: 'Two triggers would be named "nightly"' });

    k.replace = true;
    expect(problems(plan, k, here).name).toBeUndefined();
    k.agents.checker!.run = ADD;
    expect(problems(plan, k, here).agents.checker).toBe('The file does not define "checker": choose one of your agents');
  });

  it("says what the agent choice does", () => {
    const [reader, writer, checker] = plan.agents as [AgentPlan, AgentPlan, AgentPlan];
    const digest: AgentPlan = { ...reader, name: "digest", same: "summarizer" };
    expect(agentStatus(reader, { run: ADD, create: "reader" })).toBe("You don't have it. The file's is added as “reader”.");
    expect(agentStatus(reader, { run: "mine", create: "reader" })).toBe("You don't have it. Your “mine” runs its stages.");
    expect(agentStatus(writer, { run: "writer", create: "writer-2" })).toBe("Your agent of this name has another system prompt. Yours runs its stages, unless you add the file's under another name.");
    expect(agentStatus(writer, { run: ADD, create: " writer-2 " })).toBe("Your agent of this name has another system prompt. The file's is added as “writer-2”.");
    expect(agentStatus(digest, { run: "summarizer", create: "digest" })).toBe("Your agent “summarizer” is the same. It runs its stages.");
    expect(agentStatus(checker, { run: "", create: "checker" })).toBe("The file does not define it. Choose one of your agents to run its stages.");
  });

  it("sends what was chosen", () => {
    const k = initialPicks(plan, here.agents, here.triggers);
    k.agents.checker!.run = "mine";
    k.agents.writer = { run: ADD, create: " writer-2 " };
    k.triggers.nightly!.how = "skip";
    expect(choices(plan, k)).toEqual({
      name: "triage",
      replace: false,
      agents: { reader: { create: "reader" }, writer: { create: "writer-2" }, checker: { use: "mine" } },
      triggers: { nightly: { add: false }, hourly: { add: false }, queue: { add: true, paused: true, name: "queue" } },
    });
  });

  it("says what it did in a line", () => {
    expect(summary({
      workflow: "triage",
      replaced: false,
      agents: [{ name: "reader", as: "reader", added: true }, { name: "writer", as: "writer", added: false }, { name: "checker", as: "mine", added: false }],
      triggers: [{ name: "nightly", as: "nightly", added: true }, { name: "queue", as: "queue", added: true, paused: true }, { name: "hourly", added: false, same: "hourly" }],
    })).toBe("Imported triage: added agent reader; used your agents writer, mine for checker; added triggers nightly, queue (paused); left out trigger hourly");
    expect(summary({ workflow: "t", replaced: true, agents: [], triggers: [] })).toBe("Replaced t");
  });

  it("names files and free names", () => {
    expect(exportFileName("Visit requests")).toBe("Visit-requests.fleet-workflow.yaml");
    expect(exportFileName("../x")).toBe("x.fleet-workflow.yaml");
    expect(exportFileName("///")).toBe("workflow.fleet-workflow.yaml");
    expect(freeName("a", (n) => ["a", "a-2"].includes(n))).toBe("a-3");
  });
});
