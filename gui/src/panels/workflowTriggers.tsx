// The workflow editor's Triggers: what starts the workflow, and assigning the
// fleet's triggers to it or adding new ones without leaving the graph. The
// editor keeps these changes, marked pending, until the workflow is saved:
// they are saved with it, in one write, or not at all.
import { CalendarClock, ChevronDown, ChevronRight, Ellipsis, Link2, Plus, Terminal, Webhook } from "lucide-react";
import { useState, type MouseEvent } from "react";
import { bridge } from "../api/client";
import type { Fleet, Trigger } from "../api/proto.gen";
import { triggerSummary } from "../lib/automation";
import * as wt from "../lib/workflowTriggers";
import { data } from "../store/data";
import { openDialog } from "../store/ui";
import { Badge, Button, cx, IconButton } from "../ui/basic";
import { confirm, openMenu, type MenuItem } from "../ui/overlay";
import { TriggerDialog } from "./automation";

export const TYPES: Record<string, string> = { schedule: "Schedule", webhook: "Webhook", bash: "Script" };
export const typeIcon = (t: string) => (t === "webhook" ? <Webhook size={14} /> : t === "bash" ? <Terminal size={14} /> : <CalendarClock size={14} />);

interface Props {
  f: Fleet;
  /** The workflow's saved name; none while it is not saved. */
  stored?: string;
  /** The name in the editor, which a new workflow may not have yet. */
  name: string;
  links: wt.TriggerLink[];
  /** Changes the links as they are by then. */
  onLinks: (edit: (l: wt.TriggerLink[]) => wt.TriggerLink[]) => void;
  /** The links as they are now, for what a dialog does once it is answered. */
  current: () => wt.TriggerLink[];
  say: (text: string, bad?: boolean) => void;
  /** In the import dialog: the user's own triggers, added with the import. */
  importing?: boolean;
}

export function WorkflowTriggers({ f, stored, name, links, onLinks, current, say, importing }: Props) {
  const [open, setOpen] = useState(true);
  const triggers = f.settings?.triggers ?? [];
  const rows = wt.triggerRows(triggers, stored, links);
  const pending = rows.filter((r) => r.pending).length;
  const it = name ? `"${name}"` : "this workflow";
  const only = { name, label: `${name || "This workflow"}${stored ? "" : " (not saved yet)"}` };
  const later = importing ? "Pending: it is added with the workflow when you import it, and nothing changes in the fleet until then." : "Pending: it is saved with the workflow, and nothing changes in the fleet until then.";
  // What the fleet has now: a dialog may be answered after it changed.
  const fresh = (trigger: string) => data().state?.fleets[f.name]?.settings?.triggers.find((t) => t.name === trigger);

  const assign = async (t: Trigger) => {
    if (!(await confirm({ title: `Assign "${t.name}" to ${it}?`, body: wt.retargetText(t, it, importing ? "you import it" : undefined), confirm: "Assign" }))) return say(`Nothing was assigned: "${t.name}" still starts ${wt.targetText(t)}`);
    const now = fresh(t.name);
    if (!now) return say(`"${t.name}" was deleted meanwhile: nothing was assigned`, true);
    if (!wt.startsSame(now, t)) return say(`"${t.name}" now starts ${wt.targetText(now)}: nothing was assigned, choose it again`, true);
    onLinks((l) => wt.addLink(l, { attach: t.name, was: now }));
    say(`"${t.name}" starts ${it} once you ${importing ? "import" : "save"} it`);
  };
  const askAssign = (e: MouseEvent<HTMLElement>) => {
    const options = wt.assignable(triggers, stored, current());
    openMenu(e.currentTarget, [
      { heading: "Assign a trigger of this fleet" },
      ...(options.length ? options.map((t): MenuItem => ({ label: `${t.name} · starts ${wt.targetText(t)}`, icon: typeIcon(t.type), run: () => void assign(t) })) : [{ label: "Every trigger of this fleet starts it already", disabled: true }]),
    ]);
  };

  /** Keeps a new trigger, checked as the daemon would add it. */
  const keep = async (t: Trigger, replacing?: string) => {
    const clash = wt.pendingClash(current(), t.name, replacing);
    if (clash) throw new Error(clash);
    const checked = await bridge().call<Trigger>("trigger.check", { fleet: f.name, item: { ...t, workflow: "", agentNames: [] } });
    onLinks((l) => (replacing ? wt.replaceLink(l, replacing, { create: checked }) : wt.addLink(l, { create: checked })));
    say(`${replacing ? "Changed" : "Added"} trigger "${checked.name}": it is ${importing ? "added" : "saved"} with the workflow`);
  };
  const add = () => openDialog((close) => <TriggerDialog fleet={f.name} name="" subtitle={`It starts ${it}. ${later}`} only={only} stage={(t) => keep(t)} onClose={close} />);
  const edit = (r: wt.TriggerRow) =>
    openDialog((close) =>
      r.pending === "create" ? (
        <TriggerDialog fleet={f.name} name="" subtitle={later} only={only} seed={r.trigger} stage={(t) => keep(t, r.name)} onClose={close} />
      ) : (
        <TriggerDialog fleet={f.name} name={r.name} subtitle="A stored trigger: changes are saved as you make them, as in Automation." onClose={close} />
      ),
    );
  const remove = (r: wt.TriggerRow) => {
    onLinks((l) => wt.removeLink(l, r.name));
    say(r.pending === "attach" ? `"${r.name}" stays as it is: it still starts ${r.was}` : `Removed the new trigger "${r.name}": it was never saved`);
  };
  const explain = async (r: wt.TriggerRow) => {
    const body = `Fleet keeps no trigger that starts nothing, so "${r.name}" cannot just be taken off ${it}. To stop it starting this workflow, edit it and choose the agents or the workflow it starts instead, or delete it in Automation. Nothing has changed.`;
    if (await confirm({ title: `"${r.name}" has to start something`, body, confirm: "Edit it…" })) edit(r);
  };
  const menu = (r: wt.TriggerRow): MenuItem[] => {
    if (r.pending === "create") return [{ label: "Edit…", run: () => edit(r) }, { label: "Remove", danger: true, run: () => remove(r) }];
    if (r.pending === "attach") {
      const now = fresh(r.name);
      return [{ label: "Don't assign it", run: () => remove(r) }, ...(r.problem && now ? [{ label: "Assign it again…", run: () => (onLinks((l) => wt.removeLink(l, r.name)), void assign(now)) }] : [])];
    }
    return [{ label: "Edit…", run: () => edit(r) }, { label: "Stop it starting this workflow…", run: () => void explain(r) }];
  };

  return (
    <section className={cx("wf-triggers", importing && "is-import")} data-triggers aria-label={importing ? "Your triggers" : "Triggers"}>
      <header>
        <button type="button" className="wf-triggers-toggle" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
          <b>{importing ? "Your triggers" : "Triggers"}</b>
          <Badge tone={rows.length ? "accent" : "neutral"}><span data-trigger-count>{rows.length}</span></Badge>
        </button>
        <span className="spacer" />
        <Button size="sm" variant="ghost" icon={<Link2 size={13} />} tip="Assign one of the fleet's triggers to this workflow" data-assign-trigger onClick={askAssign}>Assign</Button>
        <Button size="sm" variant="ghost" icon={<Plus size={13} />} tip="Add a trigger that starts this workflow" data-new-trigger onClick={add}>New</Button>
      </header>
      {open && (
        <>
          {rows.length === 0 && <p className="muted">{importing ? "Hook in triggers of your own: assign one of the fleet's, or add one that fires on a schedule, a webhook or when a script succeeds. They start it once it is imported." : "No trigger starts this workflow yet. Assign one of the fleet's, or add one that fires on a schedule, a webhook or when a script succeeds."}</p>}
          <ul>
            {rows.map((r) => {
              const type = r.trigger.type || "schedule";
              return (
                <li key={r.name} data-trigger={r.name} className={cx(r.pending && "is-pending", r.problem && "is-bad")} onContextMenu={(e) => (e.preventDefault(), openMenu(e, menu(r)))} onDoubleClick={() => r.pending !== "attach" && edit(r)}>
                  <span className="wf-trigger-icon">{typeIcon(type)}</span>
                  <div className="grow">
                    <b className="truncate">{r.name}</b>
                    <span className="muted mono truncate">{TYPES[type] ?? type} · {triggerSummary(r.trigger)}</span>
                    {r.was && <span className="faint truncate">until {importing ? "imported" : "saved"}: starts {r.was}</span>}
                    {r.problem && <span className="field-error">{r.problem}</span>}
                  </div>
                  <span className="wf-trigger-state">
                    {r.pending && <Badge tone="warning">pending</Badge>}
                    <Badge tone={r.trigger.disabled ? "neutral" : "success"}><span data-trigger-state>{r.trigger.disabled ? "paused" : "enabled"}</span></Badge>
                  </span>
                  <IconButton size="sm" tip={`${r.name}: actions`} icon={<Ellipsis size={14} />} onClick={(e) => openMenu(e, menu(r))} />
                </li>
              );
            })}
          </ul>
          {pending > 0 && <p className="faint wf-triggers-note">{pending === 1 ? "1 change is" : `${pending} changes are`} pending: {importing ? "Import adds" : "Save saves"} {pending === 1 ? "it" : "them"} with the workflow, or nothing. Until then nothing changes in the fleet.</p>}
        </>
      )}
    </section>
  );
}
