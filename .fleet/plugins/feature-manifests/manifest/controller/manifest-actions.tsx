// What the user can do to a manifest: reconcile it, move it, copy its payload,
// delete it. The editor's buttons and ⋯ menu and the library's right-click
// menu all act through here, so they behave the same.
import { useState } from "react";
import { Copy, FolderInput, RefreshCcw, Trash2 } from "lucide-react";
import { attempt, confirm, copyText, notify, type Fleet, type MenuItem } from "fleet";
import { payloadOf, type ManifestMeta } from "../model/manifest";
import type { ManifestLibrary } from "../repository/manifest-repository";
import type { ReconcileWorkflows } from "../../reconcile/repository/reconcile-workflows";
import type { RunStatuses } from "../../reconcile/repository/run-status";
import { reconcile } from "../../reconcile/service/reconcile-service";
import type { WorkflowRunner } from "../../reconcile/service/workflow-runner";

// ===========================================
// Interfaces
// ===========================================

/** What a manifest's actions depend on. */
export interface ManifestActionDeps {
  library: ManifestLibrary;
  fleets: Fleet[];
  workflows: ReconcileWorkflows;
  statuses: RunStatuses;
  runner: WorkflowRunner;
  /** A manifest was deleted. */
  onDeleted(id: string): void;
}

/** A manifest's actions. */
export interface ManifestActions {
  /** A reconcile is being started. */
  readonly busy: boolean;
  /** The manifest's fleet exists, so it can be reconciled. */
  readonly canReconcile: boolean;
  /** Starts a reconcile of the manifest as it is now. */
  reconcile(): Promise<void>;
  /** Deletes the manifest, once the user confirms. */
  remove(): Promise<void>;
  /** The Reconcile item, for a menu. */
  reconcileItem(): MenuItem;
  /** The other items: move, copy payload, delete. */
  menu(): MenuItem[];
}

// ===========================================
// Hooks
// ===========================================

/**
 * A manifest's actions.
 * @param meta The manifest.
 * @param body Its document, as it is now.
 * @param setBody Its document's setter; undefined removes the document.
 * @param deps The library, fleets and what reconciling needs.
 * @returns The {@link ManifestActions}.
 */
export function useManifestActions(meta: ManifestMeta, body: string, setBody: (body: string | undefined) => void, deps: ManifestActionDeps): ManifestActions {
  const [busy, setBusy] = useState(false);
  const fleet = deps.fleets.find((f) => f.name === meta.fleet);

  /** Starts a reconcile, telling the user how it went. */
  const reconcileNow = async () => {
    if (busy) return;
    setBusy(true);
    try {
      const started = await attempt(
        () => reconcile(meta, body, { runner: deps.runner, workflows: deps.workflows, fleet, record: (r) => deps.library.recordRun(meta.id, r) }),
        "Reconcile: ",
      );
      if (started) {
        notify("success", `Reconciling ${meta.name} with ${started.workflow}`);
        deps.statuses.reload();
      }
    } finally {
      setBusy(false);
    }
  };

  /** Deletes the manifest and its document, once the user confirms. */
  const remove = async () => {
    const yes = await confirm({ title: `Delete ${meta.name}?`, body: "The manifest and its reconcile history leave the library. The workflow runs it started stay.", confirm: "Delete", danger: true });
    if (!yes) return;
    setBody(undefined);
    deps.library.remove(meta.id);
    deps.onDeleted(meta.id);
  };

  return {
    busy,
    canReconcile: !!fleet,
    reconcile: reconcileNow,
    remove,
    reconcileItem: () => ({
      label: "Reconcile",
      icon: <RefreshCcw size={14} />,
      disabled: !fleet || busy,
      tip: !fleet ? `Fleet ${meta.fleet} is gone` : busy ? "Starting…" : undefined,
      run: () => void reconcileNow(),
    }),
    menu: () => [
      { label: "Move to fleet", icon: <FolderInput size={14} />, items: deps.fleets.map((f) => ({ label: f.name, checked: f.name === meta.fleet, run: () => deps.library.move(meta.id, f.name) })) },
      { label: "Copy payload", icon: <Copy size={14} />, run: () => void copyText(JSON.stringify(payloadOf(meta, body), null, 2)).then(() => notify("success", "Payload copied")) },
      { separator: true },
      { label: "Delete…", icon: <Trash2 size={14} />, danger: true, run: () => void remove() },
    ],
  };
}
