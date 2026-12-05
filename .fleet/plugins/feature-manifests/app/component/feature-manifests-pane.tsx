// The pane: the library beside the open manifest, with a border between them
// to drag. In a narrow pane only one of the two shows at a time.
import { useRef } from "react";
import { ScrollText } from "lucide-react";
import { choose, cx, Empty, prompt, useAbout, useActiveFleet, useFleets, useStored, type PaneProps } from "fleet";
import { ManifestEditor } from "../../editor/component/manifest-editor";
import { ResizeHandle } from "../../layout/component/resize-handle";
import { clampSidebarWidth, DEFAULT_SIDEBAR_WIDTH, KEY_STEP, SIDEBAR_VAR, sidebarStyle } from "../../layout/model/sidebar-width";
import type { ManifestActionDeps } from "../../manifest/controller/manifest-actions";
import { ManifestLibraryView } from "../../library/component/manifest-library";
import { useManifestLibrary } from "../../manifest/repository/manifest-repository";
import { useReconcileWorkflows } from "../../reconcile/repository/reconcile-workflows";
import { useRunStatuses } from "../../reconcile/repository/run-status";
import { daemonRunner } from "../../reconcile/service/workflow-runner";

// ===========================================
// Constants
// ===========================================

/** How many of each manifest's latest runs decide how often to poll. */
const WATCHED_RUNS = 3;

// ===========================================
// Component
// ===========================================

/**
 * The Feature manifests pane.
 * @param _ The pane's props; an app pane gets none it uses.
 * @returns The library and the open manifest.
 */
export function FeatureManifestsPane(_: PaneProps) {
  const library = useManifestLibrary();
  const workflows = useReconcileWorkflows();
  const fleets = useFleets();
  const activeFleet = useActiveFleet();
  const [selected, setSelected] = useStored("selected", "");
  const [listWidth, setListWidth] = useStored("listWidth", DEFAULT_SIDEBAR_WIDTH);
  const body = useRef<HTMLDivElement>(null);
  const meta = selected ? library.get(selected) : undefined;
  const live = new Set(fleets.map((f) => f.name));
  const tracked = library.all.filter((m) => m.runs.length > 0 && live.has(m.fleet));
  const statuses = useRunStatuses(
    tracked.map((m) => m.fleet),
    tracked.flatMap((m) => m.runs.slice(0, WATCHED_RUNS)),
  );
  useAbout(meta && live.has(meta.fleet) ? { fleet: meta.fleet } : undefined);

  /**
   * Makes a manifest and opens it, asking for its name and, when not given or
   * active, its fleet.
   * @param fleet The fleet to make it in.
   */
  const create = async (fleet?: string) => {
    const target = fleet ?? (activeFleet && live.has(activeFleet) ? activeFleet : await choose({ title: "New manifest in which fleet?", items: fleets.map((f) => ({ value: f.name, label: f.name })) }));
    if (!target) return;
    const name = await prompt({
      title: "New feature manifest",
      label: "Name",
      hint: `Its first heading, and the name each reconcile sends. It reconciles with ${target}'s workflow.`,
      placeholder: "dark-mode",
      submit: "Create",
      maxLength: 200,
      validate: (v) => (v.trim() ? "" : "Give it a name"),
    });
    if (!name?.trim()) return;
    setSelected(library.create(target, name).id);
  };

  const deps: ManifestActionDeps = {
    library,
    fleets,
    workflows,
    statuses,
    runner: daemonRunner,
    onDeleted: (id) => setSelected((was) => (was === id ? "" : was)),
  };

  return (
    <div className="feature-manifests">
      <div ref={body} className={cx("fm-body", meta && "has-selection")} style={sidebarStyle(listWidth)}>
        <ManifestLibraryView deps={deps} activeFleet={activeFleet} selected={meta?.id} onSelect={setSelected} onCreate={(f) => void create(f)} />
        <ResizeHandle
          container={body}
          cssVar={SIDEBAR_VAR}
          width={listWidth}
          initial={DEFAULT_SIDEBAR_WIDTH}
          step={KEY_STEP}
          clamp={clampSidebarWidth}
          onWidth={setListWidth}
          label="Resize the library"
        />
        <main className="fm-main">
          {meta ? (
            <ManifestEditor key={meta.id} meta={meta} deps={deps} onBack={() => setSelected("")} />
          ) : (
            <Empty icon={<ScrollText size={20} />} title="No manifest open">
              Pick one from the library, or make a new one.
            </Empty>
          )}
        </main>
      </div>
    </div>
  );
}
