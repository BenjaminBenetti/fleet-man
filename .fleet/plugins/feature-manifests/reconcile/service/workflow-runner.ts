// Starting workflow runs. Reconciling depends on the WorkflowRunner interface,
// not on the daemon, so another runner (a fake, a dry run) can stand in.
import { rpc } from "fleet";

// ===========================================
// Interfaces
// ===========================================

/** Starts a fleet's workflow with a JSON payload. */
export interface WorkflowRunner {
  /**
   * Starts a run.
   * @param fleet The fleet whose workflow it is.
   * @param workflow The workflow's name.
   * @param payload What the run receives as its trigger payload.
   * @returns The new run's id.
   */
  start(fleet: string, workflow: string, payload: unknown): Promise<string>;
}

// ===========================================
// Implementations
// ===========================================

/** Starts runs with the daemon's StartWorkflow RPC. */
export const daemonRunner: WorkflowRunner = {
  async start(fleet, workflow, payload) {
    // input_json is a protobuf `bytes` field: protojson takes it as base64.
    const { runId } = await rpc("StartWorkflow", { fleet, workflow, inputJson: base64Utf8(JSON.stringify(payload)) });
    return runId;
  },
};

// ===========================================
// Private helpers
// ===========================================

/**
 * The base64 of a string's UTF-8 bytes; `btoa` alone only takes Latin-1.
 * @param text Any string.
 * @returns Its UTF-8 encoding, in base64.
 */
function base64Utf8(text: string): string {
  const bytes = new TextEncoder().encode(text);
  let binary = "";
  for (let i = 0; i < bytes.length; i += 0x8000) binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(binary);
}
