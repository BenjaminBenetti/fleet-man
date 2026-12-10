// Workflow files: a workflow with the agents it runs and the triggers that
// start it, exported to a file and imported into a fleet. Importing lists
// what it would add: agents the fleet has already run the stages instead of
// copies, and triggers it has already are left out. The user may choose one
// of their agents for any agent, leave out any trigger, and hook in triggers
// of their own; it is all added in one change, or nothing is.
import { Bot, Upload } from "lucide-react";
import { useRef, useState } from "react";
import { bridge, errorText } from "../api/client";
import { host, type FileFilter } from "../api/host";
import type { Trigger } from "../api/proto.gen";
import { openWorkflow } from "../dock/open";
import { agentTarget, triggerSummary } from "../lib/automation";
import { withWarnings } from "../lib/instance";
import * as wf from "../lib/workflow";
import * as wi from "../lib/workflowImport";
import * as wt from "../lib/workflowTriggers";
import { TYPES, typeIcon, WorkflowTriggers } from "../panels/workflowTriggers";
import { data, useData, useFleet } from "../store/data";
import { attempt, notify, openDialog } from "../store/ui";
import { Badge, Button, Callout, CheckBox, cx, Field, Input, Select, type Option } from "../ui/basic";
import { Dialog } from "../ui/overlay";

const FILTERS: FileFilter[] = [
  { name: "Fleet workflows", extensions: ["yaml", "yml"] },
  { name: "All files", extensions: ["*"] },
];

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

/** Writes a stored workflow, the agents it runs and the triggers that start
 * it to a file the user chooses. */
export async function exportWorkflow(fleet: string, name: string): Promise<void> {
  const path = await host.savePath(wi.exportFileName(name), FILTERS);
  if (!path) return;
  const r = await attempt(() => bridge().call<{ path: string; agents: number; triggers: number }>("workflow.export", { fleet, name, path }), "Could not export: ");
  if (r) notify("success", `Exported ${name} with ${plural(r.agents, "agent")} and ${plural(r.triggers, "trigger")} to ${r.path}`);
}

/** Reads a workflow file the user chooses, and asks how to import it. */
export async function importWorkflow(fleet: string): Promise<void> {
  const [path] = await host.pick({ title: `Import a workflow into ${fleet}`, filters: FILTERS });
  if (!path) return;
  const plan = await attempt(() => bridge().call<wi.ImportPlan>("workflow.inspect", { fleet, path }), "Could not import: ");
  if (plan) openDialog((close) => <ImportDialog fleet={fleet} path={path} plan={plan} onClose={close} />);
}

function ImportDialog({ fleet, path, plan, onClose }: { fleet: string; path: string; plan: wi.ImportPlan; onClose: () => void }) {
  const f = useFleet(fleet);
  const clusters = useData((s) => s.clusters);
  const s = f?.settings;
  const here = {
    workflows: (s?.workflows ?? []).map((w) => w.name),
    agents: (s?.agents ?? []).map((a) => a.name),
    triggers: (s?.triggers ?? []).map((t) => t.name),
  };
  const [picks, setPicks] = useState(() => wi.initialPicks(plan, here.agents, here.triggers));
  const [links, setLinks] = useState<wt.TriggerLink[]>([]);
  const live = useRef(links);
  live.current = links;
  const [note, setNote] = useState<{ text: string; bad?: boolean }>();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  // A dialog that outlives a switch to another daemon must not import there.
  const gen = useRef(data().conn?.gen);
  const w = wf.normalize(plan.workflow);
  const name = picks.name.trim();
  const replacing = here.workflows.includes(name) && picks.replace;
  const pending = links.flatMap((l) => ("create" in l ? [l.create.name] : []));
  const wrong = wi.problems(plan, picks, { ...here, pending });
  const go = wi.ready(wrong) && !busy && !!f;

  const setAgent = (k: string, p: Partial<wi.AgentPick>) => setPicks((v) => ({ ...v, agents: { ...v.agents, [k]: { ...v.agents[k]!, ...p } } }));
  const setTrigger = (k: string, p: Partial<wi.TriggerPick>) => setPicks((v) => ({ ...v, triggers: { ...v.triggers, [k]: { ...v.triggers[k]!, ...p } } }));
  const onLinks = (edit: (l: wt.TriggerLink[]) => wt.TriggerLink[]) => {
    const next = edit(live.current);
    live.current = next;
    setLinks(next);
  };

  const submit = async () => {
    if (!go) return;
    setBusy(true);
    setProblem("");
    try {
      const r = await bridge().call<{ warnings: string[]; result: wi.ImportResult }>("workflow.import", { fleet, gen: gen.current, text: plan.text, choices: wi.choices(plan, picks), triggers: wt.linksToSend(links) });
      const own = links.length === 1 ? "; 1 trigger of yours starts it" : links.length ? `; ${links.length} triggers of yours start it` : "";
      notify(r.warnings.length ? "warning" : "success", withWarnings(wi.summary(r.result) + own, r.warnings));
      onClose();
      openWorkflow(fleet, r.result.workflow);
    } catch (e) {
      setProblem(errorText(e));
      setBusy(false);
    }
  };

  const nStages = Object.keys(w.stages).length;
  const nDecisions = Object.keys(w.decisions).length;
  const scripts = plan.triggers.filter((t) => t.trigger.type === "bash" && picks.triggers[t.trigger.name]?.how !== "skip");
  return (
    <Dialog
      title="Import workflow"
      subtitle={path}
      icon={<Upload size={18} />}
      size="lg"
      className="wf-import"
      deliberate
      onClose={onClose}
      onSubmit={() => void submit()}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" data-import busy={busy} disabled={!go} onClick={() => void submit()}>{replacing ? "Replace and import" : "Import"}</Button>
        </>
      }
    >
      {!f && <Callout tone="warning">Fleet {fleet} is gone: there is nothing to import into.</Callout>}
      <Field label="Workflow name" error={wrong.name} hint={`${plural(nStages, "stage")}${nDecisions ? `, ${plural(nDecisions, "decision")}` : ""}${w.entryStage ? `, starting with ${wf.starts(w).join(", ")}` : ""}.`}>
        <Input data-import-name value={picks.name} maxLength={1024} onValue={(v) => setPicks((p) => ({ ...p, name: v }))} />
      </Field>
      {here.workflows.includes(name) && (
        <CheckBox checked={picks.replace} onChange={(replace) => setPicks((p) => ({ ...p, replace }))}>
          Replace the saved workflow “{name}”. The triggers that start it keep starting it.
        </CheckBox>
      )}

      <section className="wf-import-list" aria-label="Agents">
        <h4>Agents</h4>
        <p className="field-hint">The agents its stages run. You don't get a copy of one you have already: yours runs its stages. Choose one of your agents to run any of them instead.</p>
        {plan.agents.map((a) => (
          <AgentRow key={a.name} a={a} pick={picks.agents[a.name]!} error={wrong.agents[a.name]} mine={here.agents} missing={!!a.agent && agentTarget(a.agent, clusters).missing} label={a.agent ? agentTarget(a.agent, clusters).label : ""} onPick={(p) => setAgent(a.name, p)} />
        ))}
      </section>

      <section className="wf-import-list" aria-label="Triggers in the file">
        <h4>Triggers in the file</h4>
        {plan.triggers.length === 0 ? (
          <p className="field-hint">None: the file has no trigger that starts it.</p>
        ) : (
          <p className="field-hint">Each starts the imported workflow. Leave out any you don't want; one you have already is left out unless you choose otherwise.</p>
        )}
        {scripts.length > 0 && (
          <Callout tone="warning" title="Read scripts before you add them">
            A script trigger runs its script on this daemon's host, with your rights, each time it is due. Script triggers are added paused unless you choose otherwise.
          </Callout>
        )}
        {plan.triggers.map((t) => (
          <TriggerRow key={t.trigger.name} t={t} pick={picks.triggers[t.trigger.name]!} error={wrong.triggers[t.trigger.name]} mine={s?.triggers ?? []} workflow={name} onPick={(p) => setTrigger(t.trigger.name, p)} />
        ))}
      </section>

      {f && <WorkflowTriggers f={f} stored={replacing ? name : undefined} name={name} links={links} onLinks={onLinks} current={() => live.current} say={(text, bad) => setNote({ text, bad })} importing />}
      {note && <p className={cx("field-hint", note.bad && "field-error")} data-import-note>{note.text}</p>}
      {problem && <p className="field-error selectable" data-import-problem>{problem}</p>}
    </Dialog>
  );
}

function AgentRow({ a, pick, error, mine, missing, label, onPick }: { a: wi.AgentPlan; pick: wi.AgentPick; error?: string; mine: string[]; missing: boolean; label: string; onPick: (p: Partial<wi.AgentPick>) => void }) {
  const adding = pick.run === wi.ADD;
  const [badge, tone] = !a.agent ? ["not in the file", "warning"] as const : a.same ? ["you have it", "success"] as const : a.named ? ["name taken", "warning"] as const : ["new", "accent"] as const;
  const status = !a.agent
    ? a.named
      ? "The file does not define it: your agent of this name runs its stages."
      : "The file does not define it, and you have no agent of this name."
    : a.same === a.name
      ? "You have this agent: yours runs its stages."
      : a.same
        ? `Your agent “${a.same}” is the same: it runs its stages.`
        : a.named
          ? `Your agent of this name has another ${a.differs.join(" and ")}: it runs its stages, unless you add the file's under another name.`
          : "You don't have it: it is added.";
  const options: Option[] = [
    ...(a.agent ? [{ value: wi.ADD, label: a.named || a.same ? "A new agent, the file's" : `A new agent, “${a.name}”` }] : []),
    ...(!pick.run ? [{ value: "", label: "Choose one of your agents…", disabled: true }] : []),
    ...mine.map((n) => ({ value: n, label: n === a.same ? `${n} (the same)` : n === a.name ? `${n} (same name)` : n })),
    ...(pick.run && pick.run !== wi.ADD && !mine.includes(pick.run) ? [{ value: pick.run, label: `${pick.run} (gone)` }] : []),
  ];
  return (
    <div className="wf-import-row" data-import-agent={a.name}>
      <Bot size={15} className="wf-import-icon" />
      <div className="grow">
        <div className="row">
          <b className="truncate">{a.name}</b>
          <Badge tone={tone}>{badge}</Badge>
        </div>
        <p className="field-hint">
          Runs {a.stages.join(", ")}
          {label && ` · on ${label}`}. {status}
        </p>
        {a.agent && (
          <details className="wf-import-def">
            <summary>What it runs</summary>
            <pre className="code selectable">{a.agent.command}{a.agent.systemPrompt ? `\n\nSystem prompt:\n${a.agent.systemPrompt}` : ""}</pre>
          </details>
        )}
        <div className="two">
          <Field label="Its stages run on" error={adding ? undefined : error}>
            <Select data-import-run value={pick.run} options={options} onValue={(run) => onPick({ run })} />
          </Field>
          {adding && (
            <Field label="New agent's name" error={error}>
              <Input data-import-agent-name className="mono" value={pick.create} maxLength={1024} onValue={(create) => onPick({ create })} />
            </Field>
          )}
        </div>
        {adding && missing && <p className="field-error">It runs on cluster “{a.agent?.kubeCluster}”, which this daemon has no connection to: add that connection, or run its stages on one of your agents.</p>}
      </div>
    </div>
  );
}

const HOW: Option<wi.TriggerHow>[] = [
  { value: "add", label: "Add it" },
  { value: "paused", label: "Add it, paused" },
  { value: "skip", label: "Leave it out" },
];

function TriggerRow({ t, pick, error, mine, workflow, onPick }: { t: wi.TriggerPlan; pick: wi.TriggerPick; error?: string; mine: Trigger[]; workflow: string; onPick: (p: Partial<wi.TriggerPick>) => void }) {
  const tr = t.trigger;
  const type = tr.type || "schedule";
  const same = mine.find((x) => x.name === t.same);
  const startsIt = !!same && same.workflow === workflow && !same.agentNames.length;
  const status = startsIt
    ? `Your trigger “${t.same}” starts it already.`
    : same
      ? `Your trigger “${t.same}” is the same, and starts ${wt.targetText(same)}.`
      : t.taken
        ? `You have another trigger named “${tr.name}”.`
        : "";
  const filter = type === "webhook" ? (tr.filterType === "jsonpath" ? `${tr.jsonPath} = ${tr.jsonValue || "(any)"}` : `/${tr.regex}/`) : "";
  const named = pick.how !== "skip" && (t.taken || !!t.same || pick.name !== tr.name || !!error);
  return (
    <div className={cx("wf-import-row", pick.how === "skip" && "is-off")} data-import-trigger={tr.name}>
      <span className="wf-import-icon">{typeIcon(type)}</span>
      <div className="grow">
        <div className="row">
          <b className="truncate">{tr.name}</b>
          <span className="muted mono truncate">{TYPES[type] ?? type} · {triggerSummary(tr)}{filter && ` · ${filter}`}</span>
          {tr.disabled && <Badge>paused in the file</Badge>}
        </div>
        {tr.prompt && <p className="field-hint wf-import-prompt">Prompt: {tr.prompt}</p>}
        {type === "bash" && <pre className="code selectable">{tr.script}</pre>}
        {status && <p className="field-hint">{status}</p>}
        <div className="two">
          <Field label="Import">
            <Select data-import-how value={pick.how} options={HOW} onValue={(how) => onPick({ how })} />
          </Field>
          {named && (
            <Field label="As" error={error}>
              <Input data-import-trigger-name className="mono" value={pick.name} maxLength={1024} onValue={(name) => onPick({ name })} />
            </Field>
          )}
        </div>
      </div>
    </div>
  );
}
