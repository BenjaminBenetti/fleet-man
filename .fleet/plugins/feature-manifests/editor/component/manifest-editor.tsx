// One manifest open: its Markdown document to edit or preview, the Reconcile
// button, and its reconcile history.
import type { MouseEvent } from "react";
import { ArrowLeft, Ellipsis, RefreshCcw } from "lucide-react";
import { Badge, Button, Callout, IconButton, Markdown, Segmented, TextArea, ago, openMenu, useStored } from "fleet";
import { useManifestActions, type ManifestActionDeps } from "../../manifest/controller/manifest-actions";
import { lastRun, type ManifestMeta } from "../../manifest/model/manifest";
import { useManifestBody } from "../../manifest/repository/manifest-repository";
import { RunHistory } from "../../reconcile/component/run-history";
import { currentWorkflow } from "../../reconcile/repository/reconcile-workflows";

// ===========================================
// Types
// ===========================================

type Mode = "edit" | "preview";

interface Props {
  meta: ManifestMeta;
  /** The library, fleets and what reconciling needs. */
  deps: ManifestActionDeps;
  /** Goes back to the library, in a pane too narrow for both. */
  onBack(): void;
}

// ===========================================
// Component
// ===========================================

/**
 * The open manifest.
 * @param props The manifest, what its actions need, and the way back.
 * @returns The editor.
 */
export function ManifestEditor({ meta, deps, onBack }: Props) {
  const [body, setBody] = useManifestBody(meta);
  const [mode, setMode] = useStored<Mode>("mode", "edit");
  const actions = useManifestActions(meta, body, setBody, deps);
  const fleet = deps.fleets.find((f) => f.name === meta.fleet);
  const workflow = currentWorkflow(deps.workflows, fleet, meta.fleet);
  const last = lastRun(meta);
  const lastState = last && deps.statuses.of(last);

  /**
   * Keeps an edit of the document, and the name its heading gives.
   * @param next The document as it is now.
   */
  const change = (next: string) => {
    setBody(next);
    deps.library.touch(meta.id, next);
  };

  /**
   * Opens the manifest's menu.
   * @param e The click that opens it.
   */
  const more = (e: MouseEvent<HTMLButtonElement>) => openMenu(e, actions.menu());

  return (
    <section className="fm-editor">
      <header className="fm-head">
        <IconButton className="fm-back" size="sm" tip="Back to the library" icon={<ArrowLeft size={14} />} onClick={onBack} />
        <div className="fm-title">
          <b className="truncate">{meta.name}</b>
          <span className="faint truncate">
            {meta.fleet} · {workflow ? `reconciles with ${workflow}` : "no reconcile workflow yet"} · edited {ago(meta.updated)}
          </span>
        </div>
        <div className="fm-actions">
          {lastState && <Badge tone={lastState.tone}>{lastState.status}</Badge>}
          <Segmented<Mode> value={mode} onChange={setMode} options={[{ value: "edit", label: "Edit" }, { value: "preview", label: "Preview" }]} />
          <Button
            variant="primary"
            size="sm"
            icon={<RefreshCcw size={14} />}
            busy={actions.busy}
            disabled={!actions.canReconcile}
            tip={workflow ? `Run ${workflow} with this manifest as its payload` : "Pick the fleet's workflow, then run it with this manifest"}
            onClick={() => void actions.reconcile()}
          >
            Reconcile
          </Button>
          <IconButton size="sm" tip="More" icon={<Ellipsis size={14} />} onClick={more} />
        </div>
      </header>
      {!fleet && (
        <Callout tone="warning" title={`Fleet ${meta.fleet} is gone`}>
          Move the manifest to another fleet to reconcile it.
        </Callout>
      )}
      <div className="fm-doc">
        {mode === "edit" ? (
          <TextArea className="mono fm-text" value={body} spellCheck={false} onValue={change} aria-label={`${meta.name} manifest`} />
        ) : (
          <div className="fm-preview">
            <Markdown text={body} />
          </div>
        )}
      </div>
      <RunHistory meta={meta} statuses={deps.statuses} />
    </section>
  );
}
