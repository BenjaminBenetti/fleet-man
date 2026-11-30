import { Columns2, Rows2, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
import { errorText } from "../api/client";
import type { LayoutPreset } from "../api/proto.gen";
import { groupsOf, savedLayout } from "../actions/sessions";
import { saved } from "../actions/settings";
import { displayName, type Ref } from "../lib/instance";
import { groupLabel } from "../lib/sessions";
import { fromLayout, insertBeside, layoutPanes, leaf, leaves, place, removeLeaf, toLayout, type Side, type Tree } from "../lib/splitTree";
import { data } from "../store/data";
import { notify, openDialog } from "../store/ui";
import { Button, cx, Field, IconButton, Input } from "../ui/basic";
import { choose, Dialog } from "../ui/overlay";
import { SplitView } from "../ui/SplitView";

/** A layout in miniature. */
export function LayoutThumb({ layout, panes, commands }: { layout: string; panes: number; commands?: string[] }) {
  const { panes: rects } = useMemo(() => place(fromLayout(layout, Array.from({ length: Math.max(1, panes) }, (_, i) => String(i)))), [layout, panes]);
  return (
    <span className="layout-thumb" aria-hidden>
      {rects.map((r) => (
        <span key={r.session} className={cx(commands?.[Number(r.session)] && "has-command")} style={{ left: `${r.x * 100}%`, top: `${r.y * 100}%`, width: `${r.w * 100}%`, height: `${r.h * 100}%` }} />
      ))}
    </span>
  );
}

function uniqueName(fleet: string, base: string): string {
  const taken = new Set((data().state?.fleets[fleet]?.settings?.layoutPresets ?? []).map((p) => p.name));
  const root = base || "layout";
  if (!taken.has(root)) return root;
  for (let n = 2; ; n++) if (!taken.has(`${root}-${n}`)) return `${root}-${n}`;
}

export interface Seed {
  group: string;
  layout: string;
  panes: number;
}

/** Offers a new preset of a live session group's layout. */
export async function captureLayout(fleet: string): Promise<void> {
  const f = data().state?.fleets[fleet];
  const items = (f?.instances ?? []).flatMap((i) => {
    const r: Ref = { fleet, instance: i.name };
    return groupsOf(r)
      .filter((g) => !g.dead)
      .map((g) => {
        const saved = savedLayout(r, g.id);
        const seed: Seed = saved ? { group: g.id, layout: saved.layout, panes: saved.sessions.length } : { group: g.id, layout: "", panes: g.sessions.length };
        return { value: seed, label: `${displayName(i)} / ${groupLabel(g)}`, detail: seed.panes > 1 ? `${seed.panes} panes` : undefined };
      });
  });
  if (!items.length) return notify("warning", "No active sessions to capture a layout from");
  const seed = await choose({ title: "New layout preset", subtitle: "Capture the layout of:", items });
  if (seed) editLayout(fleet, undefined, seed);
}

export function editLayout(fleet: string, preset?: LayoutPreset, seed?: Seed): void {
  openDialog((close) => <LayoutDialog fleet={fleet} preset={preset} seed={seed} onClose={close} />);
}

function LayoutDialog({ fleet, preset, seed, onClose }: { fleet: string; preset?: LayoutPreset; seed?: Seed; onClose: () => void }) {
  const start = useMemo(() => {
    const layout = preset?.layout ?? seed?.layout ?? "";
    const n = Math.max(1, preset?.paneCommands.length || seed?.panes || layoutPanes(layout) || 1);
    const ids = Array.from({ length: n }, (_, i) => `p${i}`);
    return { tree: fromLayout(layout, ids), commands: Object.fromEntries(ids.map((id, i) => [id, preset?.paneCommands[i] ?? ""])) as Record<string, string> };
  }, []);
  const [name, setName] = useState(preset?.name ?? uniqueName(fleet, seed?.group ?? ""));
  const [tree, setTree] = useState<Tree>(start.tree);
  const [commands, setCommands] = useState(start.commands);
  const [next, setNext] = useState(1000);
  const [at, setAt] = useState(leaves(start.tree)[0]!);
  const [problem, setProblem] = useState("");
  const order = toLayout(tree).sessions;
  const number = (id: string) => order.indexOf(id) + 1;
  const split = (id: string, side: Side) => {
    if (order.length >= 32) return setProblem("A layout has at most 32 panes");
    const added = `p${next}`;
    setNext(next + 1);
    setTree(insertBeside(tree, id, side, leaf(added)));
    setAt(added);
  };
  const remove = (id: string) => {
    const t = removeLeaf(tree, id);
    if (!t) return;
    setTree(t);
    if (at === id) setAt(leaves(t)[0]!);
  };
  const save = async () => {
    const n = name.trim();
    if (!n) return setProblem("preset name is required");
    const presets = data().state?.fleets[fleet]?.settings?.layoutPresets ?? [];
    if (presets.some((p) => p.name === n && p.name !== preset?.name)) return setProblem(`a preset named "${n}" already exists`);
    const { layout, sessions } = toLayout(tree);
    const item: LayoutPreset = { name: n, layout, paneCommands: sessions.map((s) => (commands[s] ?? "").trim()) };
    try {
      await saved("layout.save", { fleet, name: preset?.name ?? "", item });
      notify("success", `Saved layout preset ${n}`);
      onClose();
    } catch (e) {
      setProblem(`Failed to save: ${errorText(e)}`);
    }
  };
  return (
    <Dialog
      title={preset ? "Edit layout preset" : "New layout preset"}
      subtitle="Panes run their command when a session is created from the preset"
      size="lg"
      onClose={onClose}
      onSubmit={() => void save()}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={() => void save()}>Save</Button>
        </>
      }
    >
      <Field label="Name" error={problem}>
        <Input maxLength={64} placeholder="preset-name" value={name} onValue={(v) => (setName(v), setProblem(""))} />
      </Field>
      <div className="layout-editor">
        <SplitView
          tree={tree}
          onTree={setTree}
          pane={(p) => (
            <div className={cx("layout-pane", at === p.session && "is-on")} onClick={() => setAt(p.session)}>
              <header>
                <b>{number(p.session)}</b>
                <span className="spacer" />
                <IconButton size="sm" tip="Split side by side" icon={<Columns2 size={13} />} onClick={(e) => (e.stopPropagation(), split(p.session, "right"))} />
                <IconButton size="sm" tip="Split stacked" icon={<Rows2 size={13} />} onClick={(e) => (e.stopPropagation(), split(p.session, "bottom"))} />
                {order.length > 1 && <IconButton size="sm" variant="danger" tip="Remove this pane" icon={<Trash2 size={13} />} onClick={(e) => (e.stopPropagation(), remove(p.session))} />}
              </header>
              <code className={commands[p.session] ? undefined : "faint"}>{commands[p.session] || "plain shell"}</code>
            </div>
          )}
        />
      </div>
      <Field label={`Pane ${number(at)} command`}>
        <Input
          key={at}
          className="mono"
          maxLength={512}
          placeholder="bash command (empty for plain shell)"
          value={commands[at] ?? ""}
          autoFocus
          onValue={(v) => setCommands({ ...commands, [at]: v })}
          onKeyDown={(e) => {
            const i = order.indexOf(at);
            if (e.key !== "Enter" || i === order.length - 1) return;
            e.preventDefault();
            setAt(order[i + 1]!);
          }}
        />
      </Field>
    </Dialog>
  );
}
