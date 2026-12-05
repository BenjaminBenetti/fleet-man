// A manifest's reconciles: each run's status, what it is at and when. A click
// opens the run in the app's Runs panel.
import { Badge, Collapse, Dot, ago, duration, openRuns, useStored } from "fleet";
import type { ManifestMeta, RunRef } from "../../manifest/model/manifest";
import type { RunState } from "../model/run";
import type { RunStatuses } from "../repository/run-status";

// ===========================================
// Components
// ===========================================

/**
 * The reconcile history of a manifest, newest first.
 * @param props The manifest and the runs' states.
 * @returns A collapsible list of its runs.
 */
export function RunHistory({ meta, statuses }: { meta: ManifestMeta; statuses: RunStatuses }) {
  const [open, setOpen] = useStored("historyOpen", true);
  return (
    <div className="fm-history">
      <Collapse title="Reconciles" count={meta.runs.length} open={open} onToggle={() => setOpen(!open)}>
        {meta.runs.length === 0 && <p className="muted fm-none">Not reconciled yet. Reconcile runs the fleet's workflow with this manifest as its payload.</p>}
        {meta.runs.map((r) => (
          <RunRow key={r.runId} fleet={meta.fleet} run={r} state={statuses.of(r)} />
        ))}
      </Collapse>
    </div>
  );
}

/**
 * One reconcile: its status, the stages at work or why it failed, and when.
 * @param props The fleet, the run and its state.
 * @returns A row that opens the run.
 */
function RunRow({ fleet, run, state }: { fleet: string; run: RunRef; state: RunState }) {
  const s = state.summary;
  const what = s?.failure || (state.busy && s?.stages?.length ? s.stages.join(", ") : run.workflow);
  return (
    <button type="button" className="fm-run" onClick={() => openRuns(fleet, run.workflow, run.runId)}>
      {state.busy ? <Dot tone="info" pulse /> : <Dot tone={state.tone} />}
      <Badge tone={state.tone}>{state.status}</Badge>
      <span className={s?.failure ? "grow truncate tone-text-danger" : "grow truncate muted"} data-tip={s?.failure || undefined}>
        {what}
      </span>
      {s?.finished && <span className="faint fm-dur">{duration(s.started, s.finished)}</span>}
      <span className="faint fm-when" data-tip={new Date(run.started).toLocaleString()}>
        {ago(run.started)}
      </span>
    </button>
  );
}
