// The settings page of the saved window layouts.
import { ArrowDown, ArrowUp, LayoutTemplate, MoreHorizontal, Pencil, RotateCcw, Save, Trash2 } from "lucide-react";
import { daemonName, moveLayout, removeLayout, renameLayout, saveLayoutAs, updateLayout } from "../actions/layouts";
import { switchLayout } from "../dock/dock";
import { layoutShape, type LayoutNode } from "../lib/dockLayout";
import { ago } from "../lib/instance";
import { useData } from "../store/data";
import { usePref, type SavedLayout } from "../store/ui";
import { Badge, Button, Empty, IconButton } from "../ui/basic";
import { openMenu } from "../ui/overlay";
import { Section } from "./fleet";

export function LayoutsPage() {
  const layouts = usePref("layouts");
  const current = usePref("layout");
  const here = useData((s) => s.conn?.endpoint.key ?? "");
  return (
    <>
      <div className="plugin-hero">
        <div className="grow">
          <h2>Window layouts</h2>
          <p className="muted">Arrangements of panels to switch between, from the title bar's layouts button or the command palette. Each keeps where its panels were, popped out windows too.</p>
        </div>
        <div className="row wrap">
          <Button icon={<RotateCcw size={14} />} onClick={() => void switchLayout("default")}>Default layout</Button>
          <Button variant="primary" icon={<Save size={14} />} onClick={() => void saveLayoutAs()}>Save the current one…</Button>
        </div>
      </div>
      {layouts.length === 0 ? (
        <div className="section-body">
          <Empty icon={<LayoutTemplate size={22} />} title="No saved layouts">
            Arrange the panels the way you work, then save them here or from the title bar.
          </Empty>
        </div>
      ) : (
        <Section id="layouts" title={`Saved (${layouts.length})`}>
          {layouts.map((l, i) => (
            <LayoutRow key={l.name} l={l} at={i} count={layouts.length} current={l.name === current} here={here} />
          ))}
        </Section>
      )}
    </>
  );
}

function LayoutRow({ l, at, count, current, here }: { l: SavedLayout; at: number; count: number; current: boolean; here: string }) {
  const shape = layoutShape(l.dock);
  const facts = [
    `${shape.panels} ${shape.panels === 1 ? "panel" : "panels"}`,
    shape.windows > 0 && `${shape.windows} in ${shape.windows === 1 ? "a window" : "windows"} of their own`,
    shape.floating > 0 && `${shape.floating} floating`,
    l.saved && `saved ${ago(new Date(l.saved).toISOString())}`,
  ].filter(Boolean);
  const elsewhere = (l.endpoint ?? "") !== here;
  return (
    <div className="plugin-row layout-row">
      <LayoutPreview dock={l.dock} />
      <div className="grow">
        <div className="setting-label">
          <span className="truncate">{l.name}</span>
          {current && <Badge tone="accent" title="The layout last switched to or saved">in use</Badge>}
        </div>
        <p className="field-hint">{facts.join(" · ")}</p>
        {elsewhere && <p className="field-hint">Saved on {daemonName(l.endpoint)}: its sessions and the other panels of that daemon stay closed here.</p>}
        <div className="row wrap">
          <Button size="sm" variant={current ? "default" : "primary"} icon={<LayoutTemplate size={13} />} onClick={() => void switchLayout(l)}>
            Switch to it
          </Button>
          <Button size="sm" variant="ghost" icon={<Save size={13} />} tip="Replace it with the panels open now" onClick={() => void updateLayout(l.name)}>
            Update
          </Button>
        </div>
      </div>
      <IconButton
        tip="More"
        icon={<MoreHorizontal size={15} />}
        onClick={(e) =>
          openMenu(e.currentTarget, [
            { label: "Rename…", icon: <Pencil size={14} />, run: () => void renameLayout(l.name) },
            { label: "Move up", icon: <ArrowUp size={14} />, disabled: at === 0, run: () => moveLayout(l.name, -1) },
            { label: "Move down", icon: <ArrowDown size={14} />, disabled: at === count - 1, run: () => moveLayout(l.name, 1) },
            { separator: true },
            { label: "Delete…", icon: <Trash2 size={14} />, danger: true, run: () => void removeLayout(l.name) },
          ])
        }
      />
    </div>
  );
}

/** A small picture of a layout's main window: its groups, where they are, and
 * the panel each shows. */
export function LayoutPreview({ dock }: { dock: unknown }) {
  const shape = layoutShape(dock);
  return (
    <div className="layout-preview" style={{ aspectRatio: String(shape.aspect) }} aria-hidden>
      {shape.root ? <PreviewNode n={shape.root} /> : <span className="faint">empty</span>}
    </div>
  );
}

function PreviewNode({ n }: { n: LayoutNode }) {
  if (n.kind === "leaf") {
    return (
      <div className="layout-leaf" style={{ flexGrow: n.size }} title={n.titles.join("\n")}>
        <span className="truncate">{n.titles[0]}</span>
        {n.titles.length > 1 && <span className="faint">+{n.titles.length - 1}</span>}
      </div>
    );
  }
  return (
    <div className="layout-split" style={{ flexGrow: n.size, flexDirection: n.row ? "row" : "column" }}>
      {n.children.map((c, i) => (
        <PreviewNode key={i} n={c} />
      ))}
    </div>
  );
}
