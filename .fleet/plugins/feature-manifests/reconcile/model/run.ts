// How a reconcile's workflow run is shown: its status, tone and whether it is
// still going.
import type { proto, Tone } from "fleet";
import type { RunRef } from "../../manifest/model/manifest";

// ===========================================
// Types
// ===========================================

/** The daemon's summary of a workflow run. */
export type RunSummary = proto.WorkflowRunSummary;

/** A reconcile as the pane shows it. */
export interface RunState {
  /** The run's status in words: "running", "succeeded", "starting", "unknown"… */
  status: string;
  tone: Tone;
  /** Still going, so worth polling for. */
  busy: boolean;
  /** The daemon's summary, when it lists the run. */
  summary?: RunSummary;
}

// ===========================================
// Constants
// ===========================================

/** The tone of each run status, as the app's Runs panel shows them. */
const TONE: Record<string, Tone> = {
  running: "info",
  succeeded: "success",
  needs_attention: "warning",
  failed: "danger",
  cancelled: "neutral",
  pending: "neutral",
  creating: "info",
  recovering: "warning",
  waiting: "neutral",
};

/** Statuses of a run that has not ended. */
const BUSY = new Set(["running", "pending", "creating", "recovering", "waiting"]);

/** How long a run the daemon does not list yet counts as starting, in ms. */
const STARTING_FOR = 2 * 60_000;

// ===========================================
// Functions
// ===========================================

/**
 * What to show of a reconcile.
 * @param ref The run the reconcile started.
 * @param summary The daemon's summary of it, when it lists it.
 * @returns Its state: the daemon's, "starting" for a run too new to be
 *   listed, or "unknown" for one the daemon no longer keeps.
 */
export function stateOf(ref: RunRef, summary: RunSummary | undefined): RunState {
  if (summary) return { status: summary.status.replace(/_/g, " "), tone: TONE[summary.status] ?? "neutral", busy: BUSY.has(summary.status), summary };
  const young = Date.now() - (Date.parse(ref.started) || 0) < STARTING_FOR;
  return young ? { status: "starting", tone: "info", busy: true } : { status: "unknown", tone: "neutral", busy: false };
}
