// What a feature manifest is: a Markdown document that describes a feature's
// desired state, and the history of its reconciles.

// ===========================================
// Types
// ===========================================

/** One reconcile of a manifest: the workflow run it started. */
export interface RunRef {
  runId: string;
  workflow: string;
  /** When the reconcile started it, an ISO timestamp. */
  started: string;
}

/** What the library keeps of a manifest besides its document. */
export interface ManifestMeta {
  id: string;
  /** The fleet whose reconcile workflow it runs with. */
  fleet: string;
  /** The text of the document's first `# heading`. */
  name: string;
  created: string;
  updated: string;
  /** Its reconciles, newest first. */
  runs: RunRef[];
}

/** What a reconcile hands its workflow as the trigger payload. */
export interface ReconcilePayload {
  name: string;
  body: string;
}

// ===========================================
// Constants
// ===========================================

/** How many reconciles a manifest remembers. */
export const MAX_RUNS = 50;

/** The name of a manifest whose document has no top-level heading. */
export const UNTITLED = "untitled";

// ===========================================
// Functions
// ===========================================

/**
 * The manifest's name: the text of its first top-level (`# `) heading.
 * @param body The manifest's Markdown document.
 * @returns The heading's text, or {@link UNTITLED} when there is none.
 */
export function nameOf(body: string): string {
  const m = /^#[ \t]+(.+?)[ \t#]*$/m.exec(body);
  return m?.[1]?.trim() || UNTITLED;
}

/**
 * The document a new manifest starts from.
 * @param name The new manifest's name, its first heading.
 * @returns Only the title heading, and a blank line to write below it.
 */
export function templateFor(name: string): string {
  return `# ${name}\n\n`;
}

/**
 * A new manifest's id, unique within one library.
 * @returns An id such as `fm-m1abc2d-x9k3q`.
 */
export function newId(): string {
  return `fm-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`;
}

/**
 * The payload a reconcile sends to the workflow.
 * @param meta The manifest being reconciled.
 * @param body Its Markdown document.
 * @returns `{ name, body }`, what the workflow's stages receive.
 */
export function payloadOf(meta: ManifestMeta, body: string): ReconcilePayload {
  return { name: meta.name, body };
}

/**
 * The manifest with one more reconcile in its history.
 * @param meta The manifest.
 * @param run The run its reconcile started.
 * @returns A copy with `run` first, keeping at most {@link MAX_RUNS}.
 */
export function withRun(meta: ManifestMeta, run: RunRef): ManifestMeta {
  return { ...meta, runs: [run, ...meta.runs.filter((r) => r.runId !== run.runId)].slice(0, MAX_RUNS) };
}

/**
 * The manifest's latest reconcile.
 * @param meta The manifest.
 * @returns Its newest run, or undefined when it was never reconciled.
 */
export function lastRun(meta: ManifestMeta): RunRef | undefined {
  return meta.runs[0];
}
