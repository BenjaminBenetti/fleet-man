// Which workflow reconciles each fleet's manifests: one per fleet, kept by the
// plugin.
import { useMemo } from "react";
import { useStored, type Fleet } from "fleet";

// ===========================================
// Interfaces
// ===========================================

/** Each fleet's reconcile workflow. */
export interface ReconcileWorkflows {
  /** The fleet's reconcile workflow, as it was set; it may since be gone. */
  of(fleet: string): string | undefined;
  /** Sets the fleet's reconcile workflow; undefined unsets it. */
  set(fleet: string, workflow: string | undefined): void;
}

// ===========================================
// Constants
// ===========================================

/** The name a new reconcile workflow is drafted under. */
export const DRAFT_WORKFLOW = "reconcile-features";

// ===========================================
// Hooks
// ===========================================

/**
 * Each fleet's reconcile workflow, kept between runs.
 * @returns The {@link ReconcileWorkflows} over the stored choices.
 */
export function useReconcileWorkflows(): ReconcileWorkflows {
  const [map, setMap] = useStored<Record<string, string>>("workflows", {});
  return useMemo<ReconcileWorkflows>(
    () => ({
      of: (fleet) => map[fleet],
      set: (fleet, workflow) =>
        setMap((was) => {
          const { [fleet]: _, ...rest } = was;
          return workflow ? { ...rest, [fleet]: workflow } : rest;
        }),
    }),
    [map],
  );
}

// ===========================================
// Functions
// ===========================================

/**
 * The names of a fleet's workflows.
 * @param fleet The fleet, or undefined when it does not exist.
 * @returns Its workflows' names, sorted; empty when it has none.
 */
export function workflowNames(fleet: Fleet | undefined): string[] {
  return (fleet?.settings?.workflows ?? []).map((w) => w.name).sort((a, b) => a.localeCompare(b));
}

/**
 * The fleet's reconcile workflow, if it is set and still exists.
 * @param workflows The stored choices.
 * @param fleet The fleet.
 * @param name The fleet's name, for a fleet that is gone.
 * @returns The workflow's name, or undefined.
 */
export function currentWorkflow(workflows: ReconcileWorkflows, fleet: Fleet | undefined, name: string): string | undefined {
  const set = workflows.of(name);
  return set && workflowNames(fleet).includes(set) ? set : undefined;
}
