// The daemon's view of the runs that reconciles started, polled only while the
// pane is visible: often while one is going, rarely otherwise.
import { useEffect, useMemo, useState } from "react";
import { rpc, usePane } from "fleet";
import type { RunRef } from "../../manifest/model/manifest";
import { stateOf, type RunState, type RunSummary } from "../model/run";

// ===========================================
// Interfaces
// ===========================================

/** The states of reconciles' runs. */
export interface RunStatuses {
  /** What to show of a run. */
  of(ref: RunRef): RunState;
  /** Why the last poll failed, if it did. */
  error?: Error;
  /** Reads the runs again now. */
  reload(): void;
}

// ===========================================
// Constants
// ===========================================

/** How often to poll while a reconcile runs, in ms. */
const FAST = 4_000;

/** How often to poll otherwise, in ms. */
const SLOW = 30_000;

// ===========================================
// Hooks
// ===========================================

/**
 * The states of the reconciles of these fleets.
 * @param fleets The fleets whose runs to read; ones that do not exist are left out by the caller.
 * @param refs The runs the pane shows, to know whether to poll often.
 * @returns The {@link RunStatuses}.
 */
export function useRunStatuses(fleets: string[], refs: RunRef[]): RunStatuses {
  const key = [...new Set(fleets)].sort().join("\n");
  const [fast, setFast] = useState(false);
  const [byId, setById] = useState<Map<string, RunSummary>>(new Map());
  const [error, setError] = useState<Error>();
  const [again, setAgain] = useState(0);
  const { visible } = usePane();

  useEffect(() => {
    if (!visible) return;
    const names = key ? key.split("\n") : [];
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const poll = async () => {
      const lists = await Promise.allSettled(names.map((fleet) => rpc("ListWorkflowRuns", { fleet, workflow: "" })));
      if (stopped) return;
      const failed = lists.find((l): l is PromiseRejectedResult => l.status === "rejected");
      setError(failed ? (failed.reason instanceof Error ? failed.reason : new Error(String(failed.reason))) : undefined);
      setById((was) => {
        const next = new Map(was);
        for (const l of lists) if (l.status === "fulfilled") for (const r of l.value.runs) next.set(r.runId, r);
        return next;
      });
      timer = setTimeout(() => void poll(), fast ? FAST : SLOW);
    };
    void poll();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [key, fast, again, visible]);

  const busy = refs.some((r) => stateOf(r, byId.get(r.runId)).busy);
  useEffect(() => setFast(busy), [busy]);

  return useMemo<RunStatuses>(() => ({ of: (ref) => stateOf(ref, byId.get(ref.runId)), error, reload: () => setAgain((n) => n + 1) }), [byId, error]);
}
