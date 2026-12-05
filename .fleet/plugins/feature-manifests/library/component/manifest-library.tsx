// The library: every manifest, grouped by the fleet whose workflow reconciles
// it, with each fleet's reconcile workflow on its row. A manifest's right-click
// menu reconciles it without opening it.
import { useState } from "react";
import { FileText, Plus, RefreshCcw, ScrollText } from "lucide-react";
import { Badge, Button, Collapse, cx, Dot, Empty, IconButton, Input, ago, openMenu, useStored } from "fleet";
import { useManifestActions, type ManifestActionDeps } from "../../manifest/controller/manifest-actions";
import { lastRun, type ManifestMeta } from "../../manifest/model/manifest";
import { useManifestBody } from "../../manifest/repository/manifest-repository";
import { WorkflowPicker } from "../../reconcile/component/workflow-picker";
import { currentWorkflow } from "../../reconcile/repository/reconcile-workflows";

// ===========================================
// Types
// ===========================================

interface Props {
  /** The library, fleets and what reconciling needs. */
  deps: ManifestActionDeps;
  /** The window's active fleet: its group shows even without manifests. */
  activeFleet?: string;
  /** The open manifest's id. */
  selected?: string;
  onSelect(id: string): void;
  /** Makes a manifest, in this fleet or one to be asked for. */
  onCreate(fleet?: string): void;
}

// ===========================================
// Components
// ===========================================

/**
 * The library of manifests, filterable, grouped by fleet.
 * @param props What the manifests' actions need, the selection and actions.
 * @returns The library's column.
 */
export function ManifestLibraryView({ deps, activeFleet, selected, onSelect, onCreate }: Props) {
  const { library, fleets, workflows } = deps;
  const [filter, setFilter] = useState("");
  const [collapsed, setCollapsed] = useStored<Record<string, boolean>>("collapsed", {});
  const byName = new Map(fleets.map((f) => [f.name, f]));
  const q = filter.trim().toLowerCase();
  const shown = library.all.filter((m) => !q || m.name.toLowerCase().includes(q) || m.fleet.toLowerCase().includes(q));
  const groups = groupsOf(shown, q ? undefined : activeFleet);

  return (
    <aside className="fm-list">
      <header className="fm-list-head">
        <ScrollText size={15} className="fm-mark" />
        <b className="grow truncate">Feature manifests</b>
        <IconButton size="sm" tip="New manifest" icon={<Plus size={14} />} onClick={() => onCreate()} />
      </header>
      {library.all.length > 0 && (
        <div className="fm-filter">
          <Input value={filter} onValue={setFilter} placeholder="Filter by name or fleet" aria-label="Filter manifests" />
        </div>
      )}
      <div className="fm-groups">
        {library.all.length === 0 ? (
          <Empty
            icon={<ScrollText size={20} />}
            title="No feature manifests yet"
            actions={
              <Button variant="primary" icon={<Plus size={14} />} onClick={() => onCreate()}>
                New manifest
              </Button>
            }
          >
            A manifest describes a feature's desired state. Reconcile runs its fleet's workflow with the manifest as input, now or any time later.
          </Empty>
        ) : (
          groups.map(([fleet, rows]) => (
            <Collapse
              key={fleet}
              title={
                <span className="fm-fleet">
                  <span className="truncate">{fleet}</span>
                  {!byName.has(fleet) && <Badge tone="warning">gone</Badge>}
                </span>
              }
              count={rows.length}
              open={!collapsed[fleet]}
              onToggle={() => setCollapsed((c) => ({ ...c, [fleet]: !c[fleet] }))}
              actions={
                <>
                  <WorkflowPicker fleet={byName.get(fleet)} name={fleet} workflows={workflows} />
                  <IconButton size="sm" tip={`New manifest in ${fleet}`} icon={<Plus size={14} />} disabled={!byName.has(fleet)} onClick={() => onCreate(fleet)} />
                </>
              }
            >
              {rows.length === 0 && <p className="faint fm-none">No manifests in {fleet} yet</p>}
              {rows.map((m) => (
                <ManifestRow key={m.id} meta={m} on={m.id === selected} deps={deps} onSelect={onSelect} />
              ))}
            </Collapse>
          ))
        )}
        {library.all.length > 0 && q && shown.length === 0 && <p className="muted fm-none">Nothing matches “{filter.trim()}”</p>}
      </div>
    </aside>
  );
}

/**
 * One manifest in the library: its last reconcile's status, name and when,
 * and a reconcile button that shows on hover, focus or the open manifest.
 * A click opens it; a right-click opens its menu.
 * @param props The manifest, whether it is open, what its actions need and what selects it.
 * @returns The manifest's row.
 */
function ManifestRow({ meta, on, deps, onSelect }: { meta: ManifestMeta; on: boolean; deps: ManifestActionDeps; onSelect(id: string): void }) {
  const [body, setBody] = useManifestBody(meta);
  const actions = useManifestActions(meta, body, setBody, deps);
  const last = lastRun(meta);
  const state = last && deps.statuses.of(last);
  const workflow = currentWorkflow(deps.workflows, deps.fleets.find((f) => f.name === meta.fleet), meta.fleet);
  return (
    <div
      className={cx("fm-row", on && "is-on", actions.busy && "is-busy")}
      onContextMenu={(e) => openMenu(e, [{ label: "Open", icon: <FileText size={14} />, run: () => onSelect(meta.id) }, actions.reconcileItem(), { separator: true }, ...actions.menu()])}
    >
      <button type="button" className="fm-row-open" onClick={() => onSelect(meta.id)}>
        {state ? <Dot tone={state.busy ? "info" : state.tone} pulse={state.busy || actions.busy} title={`Last reconcile: ${state.status}`} /> : <span className="fm-never" data-tip="Never reconciled" />}
        <span className="grow truncate">{meta.name}</span>
        <span className="faint fm-when">{last ? ago(last.started) : "never"}</span>
      </button>
      <IconButton
        size="sm"
        className="fm-row-reconcile"
        icon={<RefreshCcw size={13} />}
        busy={actions.busy}
        disabled={!actions.canReconcile}
        tip={!actions.canReconcile ? `Fleet ${meta.fleet} is gone` : workflow ? `Reconcile with ${workflow}` : "Reconcile"}
        onClick={() => void actions.reconcile()}
      />
    </div>
  );
}

// ===========================================
// Private helpers
// ===========================================

/**
 * The manifests grouped by fleet: fleets by name, with the active fleet's
 * group there even when it has none.
 * @param manifests The manifests to show, in the library's order.
 * @param activeFleet The active fleet, or undefined to show only groups with manifests.
 * @returns `[fleet, manifests]` pairs.
 */
function groupsOf(manifests: ManifestMeta[], activeFleet: string | undefined): [string, ManifestMeta[]][] {
  const groups = new Map<string, ManifestMeta[]>();
  if (activeFleet) groups.set(activeFleet, []);
  for (const m of manifests) groups.set(m.fleet, [...(groups.get(m.fleet) ?? []), m]);
  return [...groups].sort(([a], [b]) => a.localeCompare(b));
}
