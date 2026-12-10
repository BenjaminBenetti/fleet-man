// A fleet's automation: triggers start agents or workflows. Dropping an agent
// on a trigger makes the trigger start it.
import type { IDockviewPanelProps } from "dockview-react";
import { Bot, CalendarClock, Copy, ExternalLink, GripVertical, History, KeyRound, Plus, RefreshCw, ScrollText, Terminal, Trash2, Upload, Webhook, Workflow as WorkflowIcon } from "lucide-react";
import { useEffect, useMemo, useReducer, useRef, useState, type ReactNode, type RefObject } from "react";
import { bridge, BridgeError, errorText, rpc } from "../api/client";
import { copyText } from "../api/host";
import type { Agent, DeployTargetOption, Fleet, ListDeployTargetsReply, MutationReply, Trigger } from "../api/proto.gen";
import { addAgentToTrigger, deleteItem, itemKey, itemMenu, logIn, orderItems, setTriggerDisabled } from "../actions/automation";
import { BackendIcon } from "../dialogs/instance";
import { importWorkflow } from "../dialogs/workflowFiles";
import { closeGuards, type CloseGuard } from "../dock/dock";
import { openRuns, openTriggerLogs, openWorkflow } from "../dock/open";
import { agentRefs, agentStatus, agentTarget, nextFires, oneLineCommand, parseEvents, triggerSummary, TRIGGER_TYPES } from "../lib/automation";
import { ago, targetLabel, withWarnings } from "../lib/instance";
import { acknowledge, adopt, changedFields, patchOf, type ItemState } from "../lib/itemForm";
import { data, onSwitch, useData, useFleet } from "../store/data";
import { notify } from "../store/ui";
import { Badge, Button, Callout, CheckBox, cx, Empty, Field, IconButton, Input, Segmented, TextArea, Toggle } from "../ui/basic";
import { dragged, dropOn, endDrag, startDrag } from "../ui/dnd";
import { confirm, Dialog, Loading, openMenu } from "../ui/overlay";
import { LogView } from "./simple";

interface Pick {
  kind: "trigger" | "agent";
  name: string;
}

let forms = 0;

export function AutomationPanel({ params, api }: IDockviewPanelProps<{ fleet: string; pick?: Pick & { at: number } }>) {
  const f = useFleet(params.fleet);
  // The form's id stays when its item is renamed.
  const [pick, setPick] = useState<Pick & { id: number }>();
  const open = (kind: Pick["kind"], name: string) => setPick((p) => (p?.kind === kind && p.name === name ? p : { kind, name, id: ++forms }));
  const close = () => setPick(undefined);
  useEffect(() => {
    if (params.pick) open(params.pick.kind, params.pick.name);
  }, [params.pick?.at]);
  const guard = useRef<CloseGuard>(undefined);
  const shown = useRef(0);
  useEffect(() => {
    closeGuards.set(api.id, { dirty: (l) => !!guard.current?.dirty(l), ask: async (l) => guard.current?.ask(l) ?? true });
    return () => void closeGuards.delete(api.id);
  }, [api.id]);
  if (!f) return <Empty title={`Fleet ${params.fleet} not found`} />;
  const s = f.settings;
  const triggers = s?.triggers ?? [];
  const agents = s?.agents ?? [];
  const workflows = s?.workflows ?? [];
  const item = pick?.name ? (pick.kind === "trigger" ? triggers : agents).find((x) => x.name === pick.name) : undefined;
  // A form opens over its item, and stays when that goes.
  if (pick && (item || !pick.name)) shown.current = pick.id;
  const onName = (name: string) => setPick((p) => p && { ...p, name });
  return (
    <div className="automation">
      <div className="board" onClick={(e) => !(e.target as HTMLElement).closest(".auto-card, button") && close()}>
        <Column title="Triggers" hint="When something happens…" icon={<CalendarClock size={14} />} count={triggers.length} onAdd={() => open("trigger", "")}>
          {triggers.map((t) => <TriggerCard key={t.name} f={f} t={t} on={pick?.kind === "trigger" && pick.name === t.name} onPick={() => open("trigger", t.name)} />)}
          {triggers.length === 0 && <p className="muted">None yet. A trigger starts agents on a schedule, a webhook or when a script succeeds.</p>}
        </Column>
        <Column title="Agents" hint="…start these. Drag one onto a trigger." icon={<Bot size={14} />} count={agents.length} onAdd={() => open("agent", "")}>
          {agents.map((a) => <AgentCard key={a.name} f={f} a={a} on={pick?.kind === "agent" && pick.name === a.name} onPick={() => open("agent", a.name)} />)}
          {agents.length === 0 && <p className="muted">None yet. An agent is a command that runs in an instance of its own.</p>}
        </Column>
        <Column title="Workflows" hint="…or run these" icon={<WorkflowIcon size={14} />} count={workflows.length} onAdd={() => openWorkflow(f.name, "", "New workflow")} extra={<><IconButton size="sm" tip="Import a workflow, with its agents and triggers, from a file" data-import-workflow icon={<Upload size={14} />} onClick={() => void importWorkflow(f.name)} /><IconButton size="sm" tip="All runs" icon={<History size={14} />} onClick={() => openRuns(f.name, "")} /></>}>
          {workflows.map((w) => <WorkflowCard key={w.name} f={f} name={w.name} stages={Object.keys(w.stages).length} />)}
          {workflows.length === 0 && <p className="muted">None yet. A workflow passes results from one agent to the next.</p>}
        </Column>
      </div>
      {pick && shown.current === pick.id && (
        <aside className="drawer">
          {pick.kind === "trigger" ? (
            <TriggerForm key={pick.id} f={f} name={pick.name} stored={item as Trigger | undefined} guard={guard} onName={onName} onClose={close} />
          ) : (
            <AgentForm key={pick.id} f={f} name={pick.name} stored={item as Agent | undefined} guard={guard} onName={onName} onClose={close} />
          )}
        </aside>
      )}
    </div>
  );
}

function Column({ title, hint, icon, count, onAdd, extra, children }: { title: string; hint: string; icon: ReactNode; count: number; onAdd: () => void; extra?: ReactNode; children: ReactNode }) {
  return (
    <section className="column">
      <header>
        {icon}
        <b>{title}</b>
        <span className="faint">{count}</span>
        <span className="spacer" />
        {extra}
        <IconButton size="sm" tip={`Add ${title === "Agents" ? "an agent" : title === "Triggers" ? "a trigger" : "a workflow"}`} icon={<Plus size={15} />} onClick={onAdd} />
      </header>
      <p className="faint">{hint}</p>
      <div className="column-body">{children}</div>
    </section>
  );
}

/** Reordering by drag within one of the fleet's lists. */
function useReorder(f: Fleet, kind: "agents" | "triggers" | "workflows", name: string, names: string[]) {
  const [over, setOver] = useState<"" | "order" | "agent">("");
  const list = `${kind}:${f.name}`;
  const accepts = (e: React.DragEvent): "" | "order" | "agent" => {
    const d = dragged(e);
    if (d?.kind === "order" && d.list === list && d.name !== name) return "order";
    if (d?.kind === "agent" && d.fleet === f.name) return kind === "triggers" ? "agent" : kind === "agents" && d.name !== name ? "order" : "";
    return "";
  };
  return {
    over,
    props: {
      draggable: true,
      onDragStart: (e: React.DragEvent) => startDrag(e, kind === "agents" ? { kind: "agent", fleet: f.name, name } : { kind: "order", list, name }, name),
      onDragEnd: endDrag,
      onDragOver: (e: React.DragEvent) => {
        const a = accepts(e);
        setOver(a);
        if (a) e.preventDefault();
      },
      onDragLeave: () => setOver(""),
      onDrop: (e: React.DragEvent) => {
        const a = accepts(e);
        const d = dragged(e);
        setOver("");
        if (!a || (d?.kind !== "order" && d?.kind !== "agent")) return;
        e.preventDefault();
        if (a === "agent") void addAgentToTrigger(f.name, name, d.name);
        else void orderItems(f.name, kind, dropOn(names, d.name, name));
      },
    },
  };
}

const typeIcon = (t: string, size = 14) => (t === "webhook" ? <Webhook size={size} /> : t === "bash" ? <Terminal size={size} /> : <CalendarClock size={size} />);

function TriggerCard({ f, t, on, onPick }: { f: Fleet; t: Trigger; on: boolean; onPick: () => void }) {
  const { over, props } = useReorder(f, "triggers", t.name, (f.settings?.triggers ?? []).map((x) => x.name));
  const next = t.type !== "webhook" && !t.disabled ? nextFires(t.cron, 1)?.[0] : undefined;
  return (
    <article
      {...props}
      className={cx("auto-card", on && "is-on", t.disabled && "is-off", over && "is-drop")}
      tabIndex={0}
      onClick={onPick}
      onKeyDown={(e) => e.target === e.currentTarget && itemKey(e, f.name, "triggers", t.name) && e.preventDefault()}
      onContextMenu={(e) => openMenu(e, itemMenu(f.name, "triggers", t.name))}
    >
      <div className="row">
        <span className="faint">{typeIcon(t.type)}</span>
        <b className="truncate">{t.name}</b>
        <span className="spacer" />
        <span onClick={(e) => e.stopPropagation()}><Toggle label={`${t.name} enabled`} checked={!t.disabled} onChange={(v) => void setTriggerDisabled(f.name, t.name, !v)} /></span>
      </div>
      <p className="muted mono truncate">{triggerSummary(t)}</p>
      {next && <p className="faint">next {next.toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" })}</p>}
      <div className="row wrap">
        {t.workflow && <Badge tone="accent"><WorkflowIcon size={11} /> {t.workflow}</Badge>}
        {t.agentNames.map((a) => <Badge key={a}><Bot size={11} /> {a}</Badge>)}
      </div>
    </article>
  );
}

function AgentCard({ f, a, on, onPick }: { f: Fleet; a: Agent; on: boolean; onPick: () => void }) {
  const { over, props } = useReorder(f, "agents", a.name, (f.settings?.agents ?? []).map((x) => x.name));
  const clusters = useData((s) => s.clusters);
  const status = useData((s) => agentStatus(s.automation, f.name, a.name));
  const target = agentTarget(a, clusters);
  const used = agentRefs(f.settings, a.name);
  const uses = [used.triggers.length && (used.triggers.length === 1 ? "1 trigger" : `${used.triggers.length} triggers`), used.stages.length && (used.stages.length === 1 ? "1 stage" : `${used.stages.length} stages`)].filter(Boolean);
  return (
    <article
      {...props}
      className={cx("auto-card", on && "is-on", over && "is-drop")}
      tabIndex={0}
      onClick={onPick}
      onKeyDown={(e) => e.target === e.currentTarget && itemKey(e, f.name, "agents", a.name) && e.preventDefault()}
      onContextMenu={(e) => openMenu(e, itemMenu(f.name, "agents", a.name))}
    >
      <div className="row">
        <GripVertical size={13} className="faint" />
        <b className="truncate">{a.name}</b>
        <span className="spacer" />
        {!!status?.running && <Badge tone="success">{status.running} running</Badge>}
        {!!status?.queued && <Badge tone="warning">{status.queued} queued</Badge>}
      </div>
      <p className="muted mono truncate" data-tip={a.command}>{a.command || "default command"}</p>
      <p className={cx("faint row", target.missing && "tone-text-danger")}><BackendIcon backend={a.backend} size={12} /> {target.label}{target.missing && " (missing)"}{uses.length > 0 && ` · ${uses.join(", ")}`}</p>
      {status?.login && (
        <div className="row">
          <span className="tone-text-warning grow">⚠ {status.login}</span>
          <Button size="sm" icon={<KeyRound size={12} />} onClick={(e) => (e.stopPropagation(), void logIn(f.name, a))}>Log in</Button>
        </div>
      )}
    </article>
  );
}

function WorkflowCard({ f, name, stages }: { f: Fleet; name: string; stages: number }) {
  const { over, props } = useReorder(f, "workflows", name, (f.settings?.workflows ?? []).map((x) => x.name));
  return (
    <article
      {...props}
      className={cx("auto-card", over && "is-drop")}
      tabIndex={0}
      onClick={() => openWorkflow(f.name, name)}
      onKeyDown={(e) => e.target === e.currentTarget && itemKey(e, f.name, "workflows", name) && e.preventDefault()}
      onContextMenu={(e) => openMenu(e, itemMenu(f.name, "workflows", name))}
    >
      <div className="row">
        <WorkflowIcon size={14} className="faint" />
        <b className="truncate">{name}</b>
        <span className="spacer" />
        <IconButton size="sm" tip="Runs" icon={<History size={13} />} onClick={(e) => (e.stopPropagation(), openRuns(f.name, name))} />
      </div>
      <p className="muted">{stages === 1 ? "1 stage" : `${stages} stages`}</p>
    </article>
  );
}

// ---- forms -------------------------------------------------------------------------

/** What was typed into the form of a new item, kept while it is not shown. */
const drafts = new Map<string, unknown>();
onSwitch(() => drafts.clear());

interface ItemForm<T> {
  fleet: string;
  kind: "agent" | "trigger";
  /** The stored item's name; empty for a new one. */
  name: string;
  stored?: T;
  initial: T;
  /** The stored item as the form shows it. */
  load?: (v: T) => T;
  blocked?: (v: T) => string;
  guard: RefObject<CloseGuard | undefined>;
  onName: (name: string) => void;
  /** Whether what is typed into a new item is kept while it is not shown:
   * not in a dialog, whose Cancel adds nothing. */
  keep?: boolean;
  /** Where a new item goes instead of the daemon: it checks the item and
   * keeps it, or throws why not. */
  stage?: (v: T) => Promise<void>;
}

/** A form over a stored item: an existing one saves by itself a moment after
 * each change; a new one saves with its button. */
function useItem<T extends { name: string }>(o: ItemForm<T>) {
  const draftKey = `${o.fleet}/${o.kind}`;
  const keep = o.keep ?? true;
  const load = o.load ?? ((v: T) => v);
  const [, redraw] = useReducer((n: number) => n + 1, 0);
  const form = useRef<ItemState<T>>(undefined);
  if (!form.current) {
    const value = o.stored ? load(o.stored) : ((keep ? (drafts.get(draftKey) as T | undefined) : undefined) ?? o.initial);
    form.current = { value, clean: o.stored ? value : o.initial, base: o.stored };
  }
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const [gone, setGone] = useState(false);
  const name = useRef(o.name);
  const gen = useRef(data().conn?.gen);
  const typingName = useRef(false);
  const discarded = useRef(false);
  // Pushes during a save wait: its answer tells the same.
  const sending = useRef(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const tail = useRef<Promise<unknown>>(Promise.resolve());
  // Saves go by what was last passed: they run after others, and on unmount.
  const opts = useRef(o);
  opts.current = o;
  const now = () => form.current!;
  const set = (s: ItemState<T>) => {
    form.current = s;
    redraw();
  };
  const changed = () => changedFields(now()).length > 0;

  // Others' changes show, except in the fields that were changed here.
  useEffect(() => {
    if (o.stored && name.current && !sending.current) set(adopt(now(), o.stored, load));
    // A rename is pushed before its save is answered.
    setGone(false);
    if (o.stored || !name.current) return;
    const h = setTimeout(() => setGone(true), 1500);
    return () => clearTimeout(h);
  }, [o.stored]);

  /** Saves what changed; the reason it could not be, or "". */
  const save = (quiet = false): Promise<string> => {
    clearTimeout(timer.current);
    const run = async (): Promise<string> => {
      const { value } = now();
      const isNew = !name.current;
      const block = opts.current.blocked?.(value);
      if (block) return setProblem(block), block;
      const stage = opts.current.stage;
      if (isNew && stage) {
        setBusy(true);
        try {
          await stage(value);
          discarded.current = true;
          setProblem("");
          opts.current.onName(value.name.trim());
          return "";
        } catch (e) {
          setProblem(errorText(e));
          return errorText(e) || "failed";
        } finally {
          setBusy(false);
        }
      }
      if (!isNew && !changed()) return "";
      const sent: Partial<T> = isNew ? value : patchOf(now(), typingName.current ? ["name"] : []);
      if (!Object.keys(sent).length) return "";
      sending.current = true;
      setBusy(true);
      try {
        const r = await bridge().call<Partial<MutationReply> | null>(`${o.kind}.save`, { fleet: o.fleet, gen: gen.current, name: name.current, ...(isNew ? { item: sent } : { patch: sent }) });
        const to = sent.name?.trim() ?? name.current;
        const settings = r?.state?.fleets[o.fleet]?.settings;
        const list = (o.kind === "agent" ? settings?.agents : settings?.triggers) as { name: string }[] | undefined;
        set(acknowledge(now(), sent, list?.find((x) => x.name === to) as T | undefined, load));
        setProblem("");
        if (isNew && keep) drafts.delete(draftKey);
        if (to !== name.current) {
          name.current = to;
          opts.current.onName(to);
        }
        if (isNew || r?.warnings?.length) notify(r?.warnings?.length ? "warning" : "success", withWarnings(`Saved ${o.kind} "${to}"`, r?.warnings));
        return "";
      } catch (e) {
        if (opts.current.stored && !isNew) set(adopt(now(), opts.current.stored, load));
        // A half-made change of type is not complained about yet.
        setProblem(quiet && invalid(e) ? "" : errorText(e));
        return errorText(e) || "failed";
      } finally {
        sending.current = false;
        setBusy(false);
      }
    };
    const p = tail.current.then(run, run);
    tail.current = p;
    return p;
  };
  const flush = () => {
    typingName.current = false;
    if (name.current && changed()) void save();
  };
  const change = (p: Partial<T>, when: "now" | "soon" | "quiet" = "soon") => {
    set({ ...now(), value: { ...now().value, ...p } });
    setProblem("");
    if (!name.current) return;
    // A name is complete once its field is left.
    if ("name" in p) return void (typingName.current = true);
    clearTimeout(timer.current);
    if (when === "soon") timer.current = setTimeout(() => void save(), 900);
    else void save(when === "quiet");
  };
  /** Fills in a new item's field; not a change of the user's. */
  const suggest = (p: Partial<T>) => {
    const mine = changedFields(now());
    const free = Object.fromEntries(Object.entries(p).filter(([k]) => !mine.includes(k as keyof T))) as Partial<T>;
    set({ ...now(), value: { ...now().value, ...free }, clean: { ...now().clean, ...p } });
  };
  const discard = () => {
    discarded.current = true;
    clearTimeout(timer.current);
  };
  const what = `${o.kind} "${name.current || now().value.name || "new"}"`;
  const guard = useRef<CloseGuard>(undefined);
  guard.current = {
    dirty: (leaving) => !discarded.current && changed() && (leaving || !!name.current),
    ask: async (leaving) => {
      let why = "It has not been added yet.";
      if (name.current) {
        typingName.current = false;
        why = await save();
        if (!why) return true;
      } else if (!leaving) return true;
      if (!(await confirm({ title: "Discard unsaved changes?", body: `The ${what} has unsaved changes: ${why}`, confirm: "Discard", danger: true }))) return false;
      discard();
      return true;
    },
  };
  useEffect(() => {
    const mine: CloseGuard = { dirty: (l) => !!guard.current?.dirty(l), ask: async (l) => guard.current?.ask(l) ?? true };
    o.guard.current = mine;
    return () => {
      clearTimeout(timer.current);
      if (o.guard.current === mine) o.guard.current = undefined;
      typingName.current = false;
      // What was typed for another daemon stays with it.
      if (data().conn?.gen !== gen.current) return;
      if (!name.current) {
        if (!keep) return;
        if (!discarded.current && changed()) drafts.set(draftKey, now().value);
        else drafts.delete(draftKey);
      } else if (!discarded.current && changed()) {
        void save().then((why) => why && notify("warning", `Closed; last change to ${o.kind} "${name.current}" not saved: ${why}`));
      }
    };
  }, []);
  return { value: now().value, change, suggest, save, flush, discard, problem, busy, gone: gone && !busy, dirty: !!name.current && changed() };
}

/** Whether an error is about the value, not about reaching the daemon. */
function invalid(e: unknown): boolean {
  return !(e instanceof BridgeError && ["Unavailable", "DeadlineExceeded", "Canceled", "Aborted", "NotFound", "Internal", "PermissionDenied", "Unauthenticated"].includes(e.code));
}

function Saving({ busy, dirty, problem, isNew }: { busy: boolean; dirty: boolean; problem: string; isNew: boolean }) {
  if (isNew) return null;
  return <span className="faint">{problem ? "not saved" : busy ? "saving…" : dirty ? "…" : "saved"}</span>;
}

interface FormProps<T> {
  f: Fleet;
  name: string;
  stored?: T;
  guard: RefObject<CloseGuard | undefined>;
  onName: (name: string) => void;
  onClose: () => void;
  /** Where the form is shown: the automation panel's drawer by default. */
  shell?: Shell;
  /** Whether a new item's typing is kept while the form is not shown. */
  keep?: boolean;
}

/** A form's parts, apart from where it is shown. */
interface Frame {
  icon: ReactNode;
  title: string;
  isNew: boolean;
  /** How saving a stored item goes. */
  status: ReactNode;
  /** A stored item's own actions, in the drawer. */
  tools?: ReactNode;
  notes: ReactNode;
  body: ReactNode;
  /** The label of the button that adds a new item. */
  add: string;
  busy: boolean;
  /** Enter, or the add button: adds a new item, saves a stored one now. */
  submit: () => void;
  /** Discards a new item, closes a stored one. */
  close: () => void;
}
type Shell = (f: Frame) => ReactNode;

const drawer: Shell = (f) => (
  <form className="item-form" onSubmit={(e) => (e.preventDefault(), f.submit())}>
    <header>
      {f.icon}
      <h2>{f.title}</h2>
      <span className="spacer" />
      {f.status}
      {f.tools}
      <Button size="sm" variant="ghost" onClick={f.close}>{f.isNew ? "Discard" : "Close"}</Button>
    </header>
    {f.notes}
    <div className="item-body">
      {f.body}
      {f.isNew && <Button variant="primary" type="submit" busy={f.busy}>{f.add}</Button>}
    </div>
  </form>
);

/** The form in a dialog over another panel. A new item is added by its button
 * only: Cancel, Escape and closing add nothing. A failed add stays open with
 * what was typed. */
const inDialog =
  (subtitle?: ReactNode): Shell =>
  (f) => (
    <Dialog
      title={f.title}
      subtitle={subtitle}
      icon={f.icon}
      size="lg"
      className="item-dialog"
      onClose={f.close}
      onSubmit={f.submit}
      footer={
        <>
          {f.status}
          <span className="spacer" />
          {f.isNew ? (
            <>
              <Button variant="ghost" onClick={f.close}>Cancel</Button>
              <Button variant="primary" type="submit" busy={f.busy}>{f.add}</Button>
            </>
          ) : (
            <Button variant="primary" onClick={f.close}>Done</Button>
          )}
        </>
      }
    >
      {f.notes}
      {f.body}
    </Dialog>
  );

const sameTarget = (a: { backend: string; kubeCluster?: string } | undefined, b: { backend: string; kubeCluster?: string } | undefined) => a?.backend === b?.backend && (a?.kubeCluster ?? "") === (b?.kubeCluster ?? "");

function AgentForm({ f, name, stored, guard, onName, onClose, shell = drawer, keep }: FormProps<Agent>) {
  const clusters = useData((s) => s.clusters);
  const last = f.settings?.agents.at(-1);
  const [fallback, setFallback] = useState("");
  const [targets, setTargets] = useState<ListDeployTargetsReply>();
  const [unasked, setUnasked] = useState("");
  const isNew = !name;
  const missing = (v: Agent) => {
    const t = agentTarget(v, clusters);
    return t.missing ? `${t.label} is no longer connected: pick another target` : "";
  };
  const form = useItem<Agent>({
    fleet: f.name, kind: "agent", name, stored, guard, onName, blocked: missing, keep,
    initial: { name: "", command: last?.command ?? "", systemPrompt: "", backend: "BACKEND_TYPE_DEVCONTAINER", kubeCluster: "" },
  });
  const { value: v, change, suggest } = form;
  useEffect(() => {
    void bridge().call<{ command: string }>("agent.defaultCommand", { fleet: f.name }).then((r) => {
      setFallback(r.command);
      if (isNew && !last?.command) suggest({ command: r.command });
    }, () => undefined);
  }, [f.name]);
  const askTargets = () => {
    setUnasked("");
    const take = (r: ListDeployTargetsReply) => {
      setTargets(r);
      const d = r.defaultTarget;
      if (isNew && d && r.targets.some((t) => sameTarget(t.target, d))) suggest({ backend: d.backend, kubeCluster: d.kubeCluster });
    };
    rpc("ListDeployTargets", { fleet: f.name }).then(take, (e: unknown) => {
      setUnasked(errorText(e));
      take(anyTarget());
    });
  };
  useEffect(askTargets, [f.name]);
  const listed = (targets?.targets ?? []).filter((t) => t.target && t.target.backend !== "BACKEND_TYPE_UNSPECIFIED");
  const known = listed.some((t) => sameTarget(t.target, v));
  const gone = missing(v);
  const options: DeployTargetOption[] = known || !targets ? listed : [{ target: { backend: v.backend, kubeCluster: v.kubeCluster }, available: false, reason: gone || `${targetLabel(v, clusters)} cannot create this fleet's instances: pick another target`, warnings: [] }, ...listed];
  const used = isNew ? undefined : agentRefs(f.settings, name);
  return shell({
    icon: <Bot size={16} />,
    title: name || "New agent",
    isNew,
    add: "Add agent",
    busy: form.busy,
    submit: () => (isNew ? void form.save() : form.flush()),
    close: () => (isNew && form.discard(), onClose()),
    status: <Saving {...form} isNew={isNew} />,
    tools: !isNew && <IconButton size="sm" variant="danger" tip="Delete…" icon={<Trash2 size={14} />} onClick={() => void deleteItem(f.name, "agent", name).then((ok) => ok && (form.discard(), onClose()))} />,
    notes: (
      <>
        {form.gone && <Callout tone="warning">This agent was deleted elsewhere.</Callout>}
        {(form.problem || gone) && <Callout tone="danger">{form.problem || gone}</Callout>}
      </>
    ),
    body: (
      <>
        <Field label="Name" hint={isNew ? undefined : "Renaming follows in triggers and workflows"}>
          <Input autoFocus={isNew} placeholder="agent-name" maxLength={1024} value={v.name} onValue={(x) => change({ name: x })} onBlur={form.flush} />
        </Field>
        <Field label="Command" hint={<>Runs in a terminal of its instance. <code>{"${PROMPT}"}</code>, <code>{"${SYS_PROMPT}"}</code> and <code>{"${SYS_PROMPT_TOML}"}</code> are filled in; keep them in single quotes.</>}>
          <TextArea className="mono" rows={3} maxLength={1024} placeholder={fallback} value={v.command} onValue={(x) => change({ command: oneLineCommand(x) })} onBlur={form.flush} />
        </Field>
        <div className="row wrap">
          {COMMANDS.map(([label, command]) => <Button key={label} size="sm" variant="ghost" onClick={() => change({ command }, "now")}>{label}</Button>)}
          {fallback && <Button size="sm" variant="ghost" onClick={() => change({ command: fallback }, "now")}>Default</Button>}
        </div>
        <Field label="System prompt" hint="Optional, injected into ${SYS_PROMPT}">
          <TextArea rows={8} value={v.systemPrompt} onValue={(x) => change({ systemPrompt: x })} onBlur={() => (latestTrim(v.systemPrompt) !== v.systemPrompt ? change({ systemPrompt: latestTrim(v.systemPrompt) }, "now") : form.flush())} />
        </Field>
        <Field label="Runs on">
          <div className="targets" role="radiogroup">
            {options.map((o) => (
              <button
                key={`${o.target!.backend}/${o.target!.kubeCluster}`}
                type="button"
                role="radio"
                aria-checked={sameTarget(o.target, v)}
                className={cx("target", sameTarget(o.target, v) && "is-on")}
                onClick={() => change({ backend: o.target!.backend, kubeCluster: o.target!.kubeCluster }, "now")}
              >
                <BackendIcon backend={o.target!.backend} size={16} />
                <span className="grow">
                  <span className="truncate">{targetLabel(o.target, clusters)}</span>
                  {!o.available && o.reason && <small className="field-error">{o.reason}</small>}
                </span>
              </button>
            ))}
            {!targets && <Loading what="Asking the daemon…" />}
            {unasked && (
              <div className="row">
                <span className="tone-text-warning grow">Could not ask the daemon what it offers: {unasked}</span>
                <Button size="sm" onClick={askTargets}>Retry</Button>
              </div>
            )}
          </div>
        </Field>
        {used && used.triggers.length + used.stages.length > 0 && <p className="faint">Used by {[...used.triggers.map((t) => `trigger "${t}"`), ...used.stages.map((s) => `workflow ${s}`)].join(", ")}</p>}
      </>
    ),
  });
}

/** Every target there can be, while the daemon does not say which it offers. */
function anyTarget(): ListDeployTargetsReply {
  const c = data().config;
  const targets = [
    ...(["BACKEND_TYPE_DEVCONTAINER", "BACKEND_TYPE_CODER", "BACKEND_TYPE_CODESPACES"] as const).map((backend) => ({ backend, kubeCluster: "" })),
    ...(data().clusters ?? []).map((k) => ({ backend: "BACKEND_TYPE_KUBERNETES" as const, kubeCluster: k.cluster?.id ?? "" })),
  ];
  return {
    targets: targets.map((target) => ({ target, available: true, reason: "", warnings: [] })),
    defaultTarget: c && { backend: c.defaultBackend, kubeCluster: c.defaultKubeCluster },
    hostTools: [],
    host: "",
  };
}

const latestTrim = (s: string) => s.replace(/\n+$/, "");

const COMMANDS = [
  ["Claude", "claude --system-prompt '${SYS_PROMPT}' '${PROMPT}'"],
  ["Codex", "codex -c 'developer_instructions=${SYS_PROMPT_TOML}' -- '${PROMPT}'"],
] as const;

const CRONS = [
  ["Hourly", "0 * * * *"],
  ["Daily 9:00", "0 9 * * *"],
  ["Weekdays 9:00", "0 9 * * 1-5"],
  ["Every 15 min", "*/15 * * * *"],
  ["Weekly", "0 9 * * 1"],
] as const;

/** A trigger with the type and filter it has when it names none. */
const loadTrigger = (t: Trigger): Trigger => ({ ...t, type: t.type || "schedule", filterType: t.filterType || "regex" });

interface TriggerFormProps extends FormProps<Trigger> {
  /** The workflow a new trigger starts, shown instead of the choice of what
   * it starts: the workflow editor's, which may not be saved yet. */
  only?: { name: string; label: string };
  /** What a new trigger starts as, instead of an empty form. */
  seed?: Trigger;
  stage?: (t: Trigger) => Promise<void>;
}

function TriggerForm({ f, name, stored, guard, onName, onClose, shell = drawer, keep, only, seed, stage }: TriggerFormProps) {
  const agents = f.settings?.agents ?? [];
  const workflows = f.settings?.workflows ?? [];
  const form = useItem<Trigger>({
    fleet: f.name, kind: "trigger", name, stored, guard, onName, load: loadTrigger, keep, stage,
    initial: seed ? loadTrigger(seed) : { name: "", type: "schedule", agentNames: !only && agents.length === 1 ? [agents[0]!.name] : [], prompt: "", cron: "", webhookName: "", filterType: "regex", regex: "", jsonPath: "", jsonValue: "", disabled: false, script: "", workflow: only?.name ?? "" },
  });
  const { value: v, change } = form;
  const isNew = !name;
  const type = (v.type || "schedule") as (typeof TRIGGER_TYPES)[number];
  const filter = (v.filterType || "regex") as "regex" | "jsonpath";
  const [issues, setIssues] = useState<{ cron?: string; jsonPath?: string; regex?: string }>({});
  useEffect(() => {
    const h = setTimeout(() => void bridge().call<typeof issues>("trigger.validate", { fleet: f.name, item: v }).then(setIssues, () => undefined), 250);
    return () => clearTimeout(h);
  }, [v.cron, v.jsonPath, v.regex]);
  const fires = useMemo(() => (type === "webhook" ? undefined : nextFires(v.cron, 3)), [v.cron, type]);
  const toggleAgent = (name: string, on: boolean) => change({ agentNames: agents.map((a) => a.name).filter((n) => (n === name ? on : v.agentNames.includes(n))), workflow: "" }, "now");
  return shell({
    icon: typeIcon(type, 16),
    title: name || (seed ? seed.name : "New trigger"),
    isNew,
    add: stage ? (seed ? "Keep changes" : "Add trigger") : "Add trigger",
    busy: form.busy,
    submit: () => (isNew ? void form.save() : form.flush()),
    close: () => (isNew && form.discard(), onClose()),
    status: <Saving {...form} isNew={isNew} />,
    tools: !isNew && (
      <>
        <IconButton size="sm" tip="Event logs" icon={<ScrollText size={14} />} onClick={() => openTriggerLogs(f.name, name)} />
        <IconButton size="sm" variant="danger" tip="Delete…" icon={<Trash2 size={14} />} onClick={() => void deleteItem(f.name, "trigger", name).then((ok) => ok && (form.discard(), onClose()))} />
      </>
    ),
    notes: (
      <>
        {form.gone && <Callout tone="warning">This trigger was deleted elsewhere.</Callout>}
        {form.problem && <Callout tone="danger">{form.problem}</Callout>}
      </>
    ),
    body: (
      <>
        <Field label="Name"><Input autoFocus={isNew} placeholder="trigger-name" maxLength={1024} value={v.name} onValue={(x) => change({ name: x })} onBlur={form.flush} /></Field>
        <Field label="Fires">
          <Segmented value={type} onChange={(x) => change({ type: x }, "quiet")} options={[{ value: "schedule", label: "Schedule" }, { value: "webhook", label: "Webhook" }, { value: "bash", label: "Script" }]} />
        </Field>
        <div className="setting"><div className="grow"><div className="setting-label">Enabled</div></div><Toggle label="Enabled" checked={!v.disabled} onChange={(x) => change({ disabled: !x }, "now")} /></div>
        {type !== "webhook" && (
          <>
            <Field
              label={type === "bash" ? "Check on" : "Schedule"}
              error={v.cron ? issues.cron : undefined}
              hint={fires?.length ? <>Next: {fires.map((d) => d.toLocaleString([], { weekday: "short", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })).join(" · ")} <span className="faint">(in the daemon host's time zone)</span></> : "minute hour day month weekday"}
            >
              <Input className="mono" placeholder="0 9 * * 1-5" maxLength={1024} value={v.cron} onValue={(x) => change({ cron: x })} onBlur={form.flush} />
            </Field>
            <div className="row wrap">{CRONS.map(([label, cron]) => <Button key={label} size="sm" variant="ghost" onClick={() => change({ cron }, "now")}>{label}</Button>)}</div>
          </>
        )}
        {type === "bash" && (
          <Field label="Script" hint="Runs on the daemon host; a zero exit fires and its output is the payload">
            <TextArea className="mono" rows={7} value={v.script} onValue={(x) => change({ script: x })} onBlur={form.flush} />
          </Field>
        )}
        {type === "webhook" && (
          <>
            <Field label="Webhook name" hint="Appended to the gateway URL; triggers may share it"><Input placeholder="name" maxLength={1024} value={v.webhookName} onValue={(x) => change({ webhookName: x })} onBlur={form.flush} /></Field>
            <WebhookUrl name={v.webhookName} />
            <Field label="Filter"><Segmented value={filter} onChange={(x) => change({ filterType: x }, "quiet")} options={[{ value: "regex", label: "Regex" }, { value: "jsonpath", label: "JSON path" }]} /></Field>
            {filter === "regex" ? (
              <Field label="Regex" error={v.regex ? issues.regex : undefined} hint="Matched anywhere in the body (RE2)"><Input className="mono" placeholder="event body must match" maxLength={1024} value={v.regex} onValue={(x) => change({ regex: x })} onBlur={form.flush} /></Field>
            ) : (
              <div className="two">
                <Field label="JSON path" error={v.jsonPath ? issues.jsonPath : undefined}><Input className="mono" placeholder="$.action" maxLength={1024} value={v.jsonPath} onValue={(x) => change({ jsonPath: x })} onBlur={form.flush} /></Field>
                <Field label="Equals" hint="Empty: the path is there"><Input className="mono" placeholder="opened" maxLength={1024} value={v.jsonValue} onValue={(x) => change({ jsonValue: x })} onBlur={form.flush} /></Field>
              </div>
            )}
            <FilterTest t={v} />
          </>
        )}
        <Field label="Prompt" hint="Fed to the agent as ${PROMPT}"><TextArea rows={5} value={v.prompt} onValue={(x) => change({ prompt: x })} onBlur={() => (latestTrim(v.prompt) !== v.prompt ? change({ prompt: latestTrim(v.prompt) }, "now") : form.flush())} /></Field>
        {only ? (
          <Field label="Starts" hint="A trigger starts one workflow, or agents">
            <span className="row" data-starts><WorkflowIcon size={13} /> <b className="truncate">{only.label}</b></span>
          </Field>
        ) : (
          <Field label="Starts" hint="Agents, or one workflow">
            <div className="stack tight">
              {agents.map((a) => <CheckBox key={a.name} checked={v.agentNames.includes(a.name)} onChange={(on) => toggleAgent(a.name, on)}><Bot size={13} /> {a.name}</CheckBox>)}
              {agents.length === 0 && <p className="muted">(no agents — add an agent first)</p>}
              {workflows.map((w) => (
                <div key={w.name} className="row">
                  <CheckBox checked={v.workflow === w.name} onChange={(on) => change(on ? { workflow: w.name, agentNames: [] } : { workflow: "" }, "now")}><WorkflowIcon size={13} /> {w.name}</CheckBox>
                  <IconButton size="sm" tip="Open" icon={<ExternalLink size={12} />} onClick={() => openWorkflow(f.name, w.name)} />
                </div>
              ))}
            </div>
          </Field>
        )}
      </>
    ),
  });
}

/** The agent form in a dialog over another panel, such as the workflow
 * editor, which stays as it is: Add agent adds it and calls onAdded. */
export function AgentDialog({ fleet, subtitle, onAdded, onClose }: { fleet: string; subtitle?: ReactNode; onAdded: (name: string) => void; onClose: () => void }) {
  const f = useFleet(fleet);
  const guard = useRef<CloseGuard>(undefined);
  if (!f) return <Dialog title="New agent" onClose={onClose}>Fleet {fleet} is not loaded.</Dialog>;
  return <AgentForm f={f} name="" guard={guard} keep={false} shell={inDialog(subtitle)} onName={(n) => (onClose(), onAdded(n))} onClose={onClose} />;
}

/** A trigger's form in a dialog over the workflow editor. A stored trigger
 * saves as it does in the automation panel. A new one starts the workflow
 * `only` names and goes to stage, which keeps it until that is saved. */
export function TriggerDialog({ fleet, name, subtitle, only, seed, stage, onClose }: { fleet: string; name: string; subtitle?: ReactNode; only?: TriggerFormProps["only"]; seed?: Trigger; stage?: TriggerFormProps["stage"]; onClose: () => void }) {
  const f = useFleet(fleet);
  const guard = useRef<CloseGuard>(undefined);
  // A stored trigger renamed here is followed.
  const [cur, setCur] = useState(name);
  if (!f) return <Dialog title="Trigger" onClose={onClose}>Fleet {fleet} is not loaded.</Dialog>;
  const stored = cur ? f.settings?.triggers.find((t) => t.name === cur) : undefined;
  return <TriggerForm f={f} name={cur} stored={stored} guard={guard} keep={false} shell={inDialog(subtitle)} only={only} seed={seed} stage={stage} onName={(n) => (cur ? setCur(n) : onClose())} onClose={onClose} />;
}

function WebhookUrl({ name }: { name: string }) {
  const base = useData((s) => s.remoteMcp?.publicWebhookUrl ?? "");
  const [url, setUrl] = useState("");
  useEffect(() => {
    if (base && name.trim()) void bridge().call<{ url: string }>("webhook.url", { base, name }).then((r) => setUrl(r.url), () => undefined);
    else setUrl("");
  }, [base, name]);
  const copy = () => {
    if (!base) return notify("warning", "No webhook URL yet — enable Webhook in Settings and connect to the gateway");
    if (!name.trim()) return notify("warning", "Set a webhook name first");
    void copyText(url).then(() => notify("success", "Webhook URL copied to clipboard"));
  };
  return (
    <div className="row">
      <span className={cx("mono truncate selectable", !url && "faint")}>{url || (base ? "(set a webhook name above)" : "(enable Webhook in Settings; the URL appears once the gateway connects)")}</span>
      <span className="spacer" />
      <IconButton size="sm" tip="Copy the URL" icon={<Copy size={13} />} onClick={copy} />
    </div>
  );
}

/** Tries a webhook filter on a sample body. */
function FilterTest({ t }: { t: Trigger }) {
  const [open, setOpen] = useState(false);
  const [body, setBody] = useState("");
  const [result, setResult] = useState<string>();
  useEffect(() => {
    if (!open || !body) return setResult(undefined);
    const h = setTimeout(() => void bridge().call<{ matches: boolean }>("trigger.test", { item: t, body }).then((r) => setResult(r.matches ? "matches" : "does not match"), (e: unknown) => setResult(errorText(e))), 250);
    return () => clearTimeout(h);
  }, [open, body, t.regex, t.jsonPath, t.jsonValue, t.filterType]);
  if (!open) return <div><Button size="sm" variant="ghost" onClick={() => setOpen(true)}>Try the filter…</Button></div>;
  return (
    <Field label="Sample body" action={result && <Badge tone={result === "matches" ? "success" : "warning"}>{result}</Badge>}>
      <TextArea className="mono" rows={4} placeholder='{"action":"opened"}' value={body} onValue={setBody} />
    </Field>
  );
}

// ---- event logs --------------------------------------------------------------------

export function TriggerLogsPanel({ params }: IDockviewPanelProps<{ fleet: string; trigger: string }>) {
  const [logs, setLogs] = useState<string>();
  const [problem, setProblem] = useState("");
  const [filter, setFilter] = useState("");
  const [raw, setRaw] = useState(false);
  const load = () => {
    setProblem("");
    rpc("TriggerLogs", { fleet: params.fleet, trigger: params.trigger }).then((r) => setLogs(r.logs), (e: unknown) => setProblem(`Could not load trigger logs: ${errorText(e)}`));
  };
  useEffect(load, [params.fleet, params.trigger]);
  const events = useMemo(() => parseEvents(logs ?? ""), [logs]);
  const q = filter.toLowerCase();
  const shown = events.filter((e) => !q || `${e.at} ${e.payload} ${e.outcomes.join(" ")}`.toLowerCase().includes(q));
  return (
    <div className="logs">
      <div className="row logs-tools">
        <input className="input" placeholder="Filter" value={filter} onChange={(e) => setFilter(e.target.value)} />
        <span className="faint">{events.length === 1 ? "1 event" : `${events.length} events`}</span>
        <span className="spacer" />
        <Segmented value={raw ? "raw" : "events"} onChange={(v) => setRaw(v === "raw")} options={[{ value: "events", label: "Events" }, { value: "raw", label: "Text" }]} />
        <IconButton tip="Reload" icon={<RefreshCw size={14} />} onClick={load} />
      </div>
      {problem && <Callout tone="danger">{problem}</Callout>}
      {logs === undefined && !problem && <Loading what="Loading…" />}
      {logs !== undefined && !logs.trim() && <Empty icon={<ScrollText size={20} />} title={`No events recorded for trigger "${params.trigger}"`} />}
      {raw && logs ? (
        <LogView text={logs} follow />
      ) : (
        <div className="events selectable">
          {shown.map((e) => (
            <details key={e.name} className="event">
              <summary>
                <b>{e.at ? new Date(e.at).toLocaleString() : e.name}</b>
                <span className="faint">{ago(e.at)}</span>
                <span className="grow truncate muted">{e.outcomes.at(-1)?.replace(/^\S+\s/, "") ?? "no outcome recorded"}</span>
              </summary>
              <p className="faint">{e.head.join(" · ")}</p>
              {e.payload && <pre className="code">{pretty(e.payload)}</pre>}
              {e.outcomes.map((o, i) => <Outcome key={i} text={o} fleet={params.fleet} />)}
            </details>
          ))}
        </div>
      )}
    </div>
  );
}

function pretty(s: string): string {
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch {
    return s;
  }
}

/** An outcome; a workflow run it names opens on click. */
function Outcome({ text, fleet }: { text: string; fleet: string }) {
  const run = /\b[0-9a-f]{24}\b/.exec(text)?.[0];
  return (
    <p className="muted row">
      <span className="wrap-text">{text}</span>
      {run && <Button size="sm" variant="ghost" onClick={() => openRuns(fleet, "", run)}>Open the run</Button>}
    </p>
  );
}

