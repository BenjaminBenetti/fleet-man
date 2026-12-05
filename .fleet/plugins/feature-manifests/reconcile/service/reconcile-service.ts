// Reconciling a manifest: running its fleet's reconcile workflow with the
// manifest as the trigger payload, and remembering the run.
import { choose, confirm, openWorkflow, type Fleet } from "fleet";
import { payloadOf, type ManifestMeta, type RunRef } from "../../manifest/model/manifest";
import { currentWorkflow, DRAFT_WORKFLOW, workflowNames, type ReconcileWorkflows } from "../repository/reconcile-workflows";
import type { WorkflowRunner } from "./workflow-runner";

// ===========================================
// Interfaces
// ===========================================

/** What a reconcile depends on besides the manifest. */
export interface ReconcileContext {
  runner: WorkflowRunner;
  workflows: ReconcileWorkflows;
  /** The manifest's fleet; undefined when it is gone. */
  fleet: Fleet | undefined;
  /** Keeps the run in the manifest's history. */
  record(run: RunRef): void;
}

// ===========================================
// Public functions
// ===========================================

/**
 * Starts a reconcile of a manifest.
 * @param meta The manifest.
 * @param body Its Markdown document, as it is now.
 * @param ctx The runner, the fleet and where the run is recorded.
 * @returns The run it started, or undefined when the user chose no workflow.
 * @throws When the fleet is gone or the daemon refuses the run.
 */
export async function reconcile(meta: ManifestMeta, body: string, ctx: ReconcileContext): Promise<RunRef | undefined> {
  if (!ctx.fleet) throw new Error(`Fleet ${meta.fleet} does not exist. Move the manifest to another fleet.`);
  const workflow = await pickWorkflow(ctx.fleet, ctx.workflows);
  if (!workflow) return undefined;
  const runId = await ctx.runner.start(meta.fleet, workflow, payloadOf(meta, body));
  const run: RunRef = { runId, workflow, started: new Date().toISOString() };
  ctx.record(run);
  return run;
}

/**
 * The fleet's reconcile workflow, asking the user to pick one when it is not
 * set or no longer exists. With no workflows at all it offers to make one.
 * @param fleet The fleet.
 * @param workflows The stored choices, where a pick is kept.
 * @returns The workflow's name, or undefined when there is none to use.
 */
export async function pickWorkflow(fleet: Fleet, workflows: ReconcileWorkflows): Promise<string | undefined> {
  const now = currentWorkflow(workflows, fleet, fleet.name);
  if (now) return now;
  const names = workflowNames(fleet);
  if (!names.length) {
    const make = await confirm({
      title: "No workflow to reconcile with",
      body: `${fleet.name} has no workflows yet. Reconciling runs the fleet's workflow with the manifest as its payload ({ name, body }).`,
      confirm: "New workflow",
    });
    if (make) openWorkflow(fleet.name, "", DRAFT_WORKFLOW);
    return undefined;
  }
  const picked = await choose({
    title: "Reconcile with which workflow?",
    subtitle: `Every manifest of ${fleet.name} reconciles with it. Change it from the fleet's row in the library.`,
    items: names.map((n) => ({ value: n, label: n })),
  });
  if (picked) workflows.set(fleet.name, picked);
  return picked;
}
