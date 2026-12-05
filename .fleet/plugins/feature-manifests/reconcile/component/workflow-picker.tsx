// The button on a fleet's row in the library that shows and sets the fleet's
// reconcile workflow.
import { Workflow } from "lucide-react";
import { Button, openMenu, openWorkflow, type Fleet, type MenuItem } from "fleet";
import { currentWorkflow, DRAFT_WORKFLOW, workflowNames, type ReconcileWorkflows } from "../repository/reconcile-workflows";

// ===========================================
// Types
// ===========================================

interface Props {
  /** The fleet, or undefined when it is gone. */
  fleet: Fleet | undefined;
  /** The fleet's name. */
  name: string;
  workflows: ReconcileWorkflows;
}

// ===========================================
// Component
// ===========================================

/**
 * The fleet's reconcile workflow, as a button whose menu picks another, opens
 * it in the workflow editor or drafts a new one.
 * @param props The fleet and the stored choices.
 * @returns The button.
 */
export function WorkflowPicker({ fleet, name, workflows }: Props) {
  const current = currentWorkflow(workflows, fleet, name);

  /**
   * The menu's items, made when it opens so they are of the latest workflows.
   * @returns The items.
   */
  const items = (): MenuItem[] => {
    const names = workflowNames(fleet);
    return [
      { heading: "Reconcile with" },
      ...(names.length ? names.map((n) => ({ label: n, checked: n === current, run: () => workflows.set(name, n) })) : [{ label: "No workflows yet", disabled: true }]),
      { separator: true },
      ...(current ? [{ label: `Open ${current}`, run: () => openWorkflow(name, current) }] : []),
      { label: "New workflow…", run: () => openWorkflow(name, "", DRAFT_WORKFLOW) },
    ];
  };

  return (
    <Button
      size="sm"
      variant="ghost"
      className="fm-wf"
      icon={<Workflow size={13} />}
      disabled={!fleet}
      tip={current ? `${name}'s manifests reconcile with ${current}` : `Choose the workflow that reconciles ${name}'s manifests`}
      onClick={(e) => openMenu(e, items())}
    >
      <span className="truncate">{current ?? "No workflow"}</span>
    </Button>
  );
}
