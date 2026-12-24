// A workflow drawn as a graph. Results flow left to right; a decision sits
// right of the stage whose result it reads, one way out per case, and a way
// back is an arc underneath.
import {
  Background, BackgroundVariant, BaseEdge, Controls, EdgeLabelRenderer, getBezierPath, Handle, MarkerType, MiniMap, Position, ReactFlow, ReactFlowProvider,
  useConnection, useNodesInitialized, useNodesState, useReactFlow, useUpdateNodeInternals, type Connection, type Edge, type EdgeProps, type Node, type NodeProps,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { ArrowRight, Bell, Bot, CornerDownLeft, FileText, Flag, GitFork, Hand, Plus, Rocket, Split, SquareTerminal, Zap } from "lucide-react";
import { createContext, memo, useContext, useEffect, useMemo, useRef, useState, type DragEvent, type MouseEvent, type ReactNode, type RefObject } from "react";
import type { Workflow, WorkflowCase, WorkflowStage } from "../api/proto.gen";
import * as wf from "../lib/workflow";
import { cx, Spinner } from "../ui/basic";
import { dragged } from "../ui/dnd";

export interface XY {
  x: number;
  y: number;
}

const TRIGGER = "@trigger";
const WIDTH = 220;
const DECISION_WIDTH = 236;
const FIT = { padding: { x: 36, top: 36, bottom: 72 }, maxZoom: 1 };

export interface EdgeInfo {
  kind: "input" | "previous" | "route" | "case" | "decides" | "back";
  /** What the edge belongs to: the stage that reads, the stage whose own
   * route it is, or the decision whose case or input it is. */
  stage: string;
  names: string[];
}

export interface GraphProps {
  workflow: Workflow;
  positions?: Record<string, XY>;
  selected?: string;
  states?: Record<string, StageState>;
  onAnswer?: (stage: string, round: number, question: string) => void;
  /** The case each decision took (a run's view). */
  decided?: Record<string, string>;
  /** The stages that may be picked now; the others are dimmed. */
  pickable?: string[];
  onSelect?: (stage: string | undefined) => void;
  onMove?: (positions: Record<string, XY>) => void;
  /** A connection was drawn; `loop` from the stage's way-back port. */
  onConnect?: (from: string, to: string, loop: boolean) => void;
  /** A decision's case was drawn to a stage: `value` is the case's, none for
   * a new one; `loop` from the decision's way-back port. */
  onCaseConnect?: (decision: string, value: string | undefined, to: string, loop: boolean) => void;
  canConnect?: (from: string, to: string, loop: boolean, handle?: string) => boolean;
  /** A connection was dropped on the canvas, from the handle `handle`. */
  onGrow?: (from: string, at: XY, e: MouseEvent, handle?: string) => void;
  /** The fleet whose agents can be dropped. */
  agentsOf?: string;
  onDropAgent?: (agent: string, at: XY) => void;
  /** The palette's decision was dropped: on a stage, or on the canvas at `at`. */
  onDropDecision?: (at: XY, stage?: string) => void;
  /** The palette's notify or start stage was dropped at `at`: on a stage or a
   * decision (`on`), or on the canvas. */
  onDropAgentless?: (kind: wf.Agentless, at: XY, on?: string) => void;
  /** A case being added to a decision: its value is typed in the node. */
  newCase?: { decision: string; preset: Partial<WorkflowCase>; key: number };
  /** A decision's "+ case" was clicked. */
  onAddCase?: (decision: string) => void;
  /** A case's value was typed in its node: the new case's, or a new value
   * for the case `was`. Says why it was refused, or "". */
  onCaseValue?: (decision: string, value: string, was?: string) => string;
  onCaseCancel?: () => void;
  onNodeMenu?: (e: MouseEvent, stage: string) => void;
  onEdgeMenu?: (e: MouseEvent, edge: EdgeInfo) => void;
  onPaneMenu?: (e: MouseEvent, at: XY) => void;
  onEdge?: (edge: EdgeInfo) => void;
  children?: ReactNode;
}

export interface StageState {
  state: string;
  rounds: number;
  asking?: Pick<wf.Visit, "round" | "questions">;
}

interface StageData extends Record<string, unknown> {
  id: string;
  agent: string;
  /** What it is and does when no agent runs it: a notify stage's message, or
   * the workflow a start stage starts. */
  agentless?: { kind: wf.Agentless; text: string; waits: boolean };
  entry: boolean;
  prompt: boolean;
  guard?: string;
  switchOn: string;
  routes: Workflow["stages"][string]["routes"];
  state?: StageState;
  dim: boolean;
  editable: boolean;
}

interface DecisionData extends Record<string, unknown> {
  id: string;
  from: string;
  field: string;
  cases: [string, WorkflowCase][];
  chosen?: string;
  /** The case being added here, before it has a value. */
  adding?: { preset: Partial<WorkflowCase>; key: number };
  dim: boolean;
  editable: boolean;
}

const agentlessOf = (s: WorkflowStage): StageData["agentless"] => {
  const kind = wf.agentless(s);
  return kind && { kind, text: (kind === "notify" ? s.notify?.message : s.start?.workflow) ?? "", waits: wf.waits(s) };
};
/** How a stage without an agent is drawn, what it says with no text yet, and
 * its state once it is done. */
export const AGENTLESS = {
  notify: { Icon: Bell, blank: "notifies you", done: "notified" },
  start: { Icon: Rocket, blank: "starts no workflow yet", done: "started" },
};

/** What nodes edit in place, always the graph's latest props. */
const Edit = createContext<RefObject<GraphProps> | undefined>(undefined);

const heightOf = (cases: number) => 62 + (cases ? 22 + cases * 22 : 0);
const sorted = <T,>(o: Record<string, T>) => Object.entries(o).sort(([a], [b]) => (a < b ? -1 : 1));

/** Where each stage and decision goes when nobody moved it. */
export function layout(w: Workflow): Record<string, XY> {
  const out: Record<string, XY> = {};
  // A stage a decision leads to sits in the row of its case, so case edges
  // do not cross.
  const rank = (id: string) => {
    const g = wf.guardsOf(w, id)[0];
    return g ? Object.keys(w.decisions[g.decision]!.cases).sort().indexOf(g.cases[0]!) : -1;
  };
  wf.graphLevels(w).forEach((column, level) => {
    const ids = [...column].sort((a, b) => rank(a) - rank(b));
    const heights = ids.map((id) => (w.decisions[id] ? heightOf(Object.keys(w.decisions[id].cases).length + 1) : heightOf(Object.keys(w.stages[id]!.routes).length)) + 36);
    let y = -heights.reduce((a, b) => a + b, 0) / 2;
    ids.forEach((id, i) => {
      out[id] = { x: level * (WIDTH + 110), y };
      y += heights[i]!;
    });
  });
  return out;
}

const StageNode = memo(function StageNode({ data, selected }: NodeProps<Node<StageData>>) {
  const props = useContext(Edit);
  const cases = Object.entries(data.routes).sort(([a], [b]) => (a < b ? -1 : 1));
  const st = data.state?.state ?? "";
  const asking = data.state?.asking;
  const { kind, text = "", waits } = data.agentless ?? {};
  const Icon = kind ? AGENTLESS[kind].Icon : Bot;
  return (
    <div className={cx("wf-node", kind && `is-agentless is-${kind}`, selected && "is-selected", data.dim && "is-dim", st && `is-${st}`)}>
      <Handle type="target" position={Position.Left} id="in" isConnectable={data.editable} />
      <div className="wf-head">
        <span className="wf-mark">{asking ? <Hand size={14} className="question-mark" aria-label="Waiting for user" role="img" data-tip="Waiting for user" /> : st === "running" || st === "creating" || st === "recovering" ? <Spinner size={13} /> : <Icon size={14} />}</span>
        <span className="grow">
          <b className="truncate">{data.id}</b>
          <small className="truncate" data-tip={text || undefined}>{!kind ? data.agent : !text ? AGENTLESS[kind].blank : kind === "start" ? `${waits ? "waits for" : "starts"} ${text}` : text}</small>
        </span>
        {data.prompt && <span className="wf-tag" data-tip="Has instructions of its own"><FileText size={11} /></span>}
        {data.entry && <span className="wf-tag" data-tip="Entry stage"><Zap size={11} /></span>}
        {!!data.state && data.state.rounds > 1 && <span className="wf-tag" data-tip={`${data.state.rounds} visits`}>×{data.state.rounds}</span>}
      </div>
      {asking ? (
        <div className="wf-state wf-question">
          Waiting for user
          {asking.questions?.map((q) => (
            <button type="button" className="link nodrag nopan" key={q.id} onClick={(e) => { e.stopPropagation(); props?.current.onAnswer?.(data.id, asking.round, q.id); }}>
              <SquareTerminal size={12} /> Answer in terminal
            </button>
          ))}
        </div>
      ) : st && <div className="wf-state">{kind && st === "succeeded" ? (waits ? "ended" : AGENTLESS[kind].done) : waits && st === "running" ? "waiting" : st}</div>}
      {!st && data.guard && <div className="wf-state">when {data.guard}</div>}
      {cases.length > 0 && (
        <div className="wf-cases">
          <div className="wf-switch"><GitFork size={11} /> {data.switchOn}</div>
          {cases.map(([v, r]) => (
            <div key={v} className={cx("wf-case", r.returnTo ? "is-loop" : `is-${r.finish}`)}>
              <span className="truncate">{v}</span>
              <span className="truncate">
                {r.returnTo ? <><CornerDownLeft size={11} /> {r.returnTo} · max {r.maxReturns}</> : <><Flag size={11} /> {r.finish.replace("_", " ")}</>}
              </span>
            </div>
          ))}
        </div>
      )}
      <Handle type="source" position={Position.Right} id="out" isConnectable={data.editable} data-tip={data.editable ? "Drag to a stage that should get this result" : undefined} />
      {!kind && <Handle type="source" position={Position.Bottom} id="loop" isConnectable={data.editable} className="wf-loop" style={{ left: "68%" }} data-tip={data.editable ? "Drag to an earlier stage to loop back" : undefined} />}
      {/* Never shown, so a way back only ends here. */}
      <Handle type="target" position={Position.Bottom} id="back" isConnectable={data.editable} isConnectableStart={false} className="wf-back" style={{ left: "32%" }} />
    </div>
  );
});

const caseKind = (c: WorkflowCase) => (c.to ? "is-to" : c.returnTo ? "is-loop" : `is-${c.finish}`);

/** Where a case goes, as its row shows it. */
const destination = (c: WorkflowCase) =>
  c.to ? <><ArrowRight size={11} /> {c.to}</> : c.returnTo ? <><CornerDownLeft size={11} /> {c.returnTo} · max {c.maxReturns}</> : <><Flag size={11} /> {c.finish.replace("_", " ")}</>;

/** A case's value, typed in its row: Enter keeps it, Escape or an empty value
 * leaves it as it was, and leaving the field keeps it if it can. */
function CaseValue({ value, onDone, onCancel }: { value: string; onDone: (value: string) => string; onCancel: () => void }) {
  const [text, setText] = useState(value);
  const [bad, setBad] = useState("");
  const ref = useRef<HTMLInputElement>(null);
  const over = useRef(false);
  useEffect(() => {
    ref.current?.focus();
    ref.current?.select();
  }, []);
  const finish = (cancel: boolean) => {
    if (over.current) return;
    const v = text.trim();
    if (cancel || !v || v === value) {
      over.current = true;
      return onCancel();
    }
    const why = onDone(v);
    if (!why) over.current = true;
    setBad(why);
    return why;
  };
  return (
    <input
      ref={ref}
      className={cx("wf-case-input nodrag nopan", bad && "is-bad")}
      data-case-input
      value={text}
      placeholder="value, e.g. approve"
      maxLength={64}
      spellCheck={false}
      data-tip={bad || "Enter keeps it, Esc leaves it"}
      onChange={(e) => (setText(e.target.value), setBad(""))}
      onKeyDown={(e) => {
        if (e.key !== "Enter" && e.key !== "Escape") return;
        e.preventDefault();
        e.stopPropagation();
        finish(e.key === "Escape");
      }}
      // Clicking away keeps a good value and drops one that was refused.
      onBlur={() => finish(false) && finish(true)}
    />
  );
}

const DecisionNode = memo(function DecisionNode({ id, data, selected }: NodeProps<Node<DecisionData>>) {
  const edit = useContext(Edit);
  const [renaming, setRenaming] = useState<string>();
  // Handles are measured when the node changes size: a case replacing "no
  // cases yet", or another's value, would leave its port unknown, with no
  // edge drawn from it and no drag starting there.
  const update = useUpdateNodeInternals();
  const ports = data.cases.map(([v, c]) => `${v}${c.to ? ">" : ""}`).join("\n");
  useEffect(() => update(id), [ports, data.editable, !!data.adding, renaming]);
  return (
    <div className={cx("wf-node wf-decision", selected && "is-selected", data.dim && "is-dim", data.chosen !== undefined && "is-decided")}>
      <Handle type="target" position={Position.Left} id="in" isConnectable={data.editable} isConnectableStart={false} />
      <div className="wf-head">
        <span className="wf-mark"><Split size={14} /></span>
        <span className="grow">
          <b className="truncate">{data.id}</b>
          <small className="truncate">{data.from ? `${data.from} sets ${data.field}` : "decides on no stage"}</small>
        </span>
      </div>
      <div className="wf-cases">
        {data.cases.map(([v, c]) => (
          <div key={v} className={cx("wf-case", caseKind(c), data.chosen === v && "is-chosen")} data-tip={renaming === v ? undefined : c.meaning || undefined} data-case-row={v}>
            {renaming === v ? (
              <CaseValue value={v} onCancel={() => setRenaming(undefined)} onDone={(to) => {
                const why = edit?.current.onCaseValue?.(data.id, to, v) ?? "";
                if (!why) setRenaming(undefined);
                return why;
              }} />
            ) : (
              <span className="truncate" onDoubleClick={data.editable ? (e) => (e.stopPropagation(), setRenaming(v)) : undefined}>{v}</span>
            )}
            <span className="truncate">{destination(c)}</span>
            {(c.to || data.editable) && <Handle type="source" position={Position.Right} id={`case:${v}`} isConnectable={data.editable} data-tip={data.editable ? (c.to ? "Drag to another stage to change what it runs" : "Drag to a stage to run it, or to an earlier one to go back") : undefined} />}
          </div>
        ))}
        {data.cases.length === 0 && !data.adding && <div className="wf-case is-empty"><span className="faint">no cases yet</span></div>}
        {data.adding && (
          <div key={data.adding.key} className={cx("wf-case is-adding", caseKind(wf.caseOf(data.adding.preset)))}>
            <CaseValue value="" onCancel={() => edit?.current.onCaseCancel?.()} onDone={(v) => edit?.current.onCaseValue?.(data.id, v) ?? ""} />
            <span className="truncate">{destination(wf.caseOf(data.adding.preset))}</span>
          </div>
        )}
        {data.editable && (
          <div className="wf-case is-new">
            <button type="button" className="nodrag nopan" data-add-case-inline data-tip="Add a case here: type its value" onClick={(e) => (e.stopPropagation(), edit?.current.onAddCase?.(data.id))}>
              <Plus size={11} /> case
            </button>
            <span className="faint">drag to a stage</span>
            <Handle type="source" position={Position.Right} id="new" isConnectable data-tip="Drag to the stage this new case should run" />
          </div>
        )}
      </div>
      <Handle type="source" position={Position.Bottom} id="loop" isConnectable={data.editable} className="wf-loop" style={{ left: "68%" }} data-tip={data.editable ? "Drag to this stage or an earlier one to go back" : undefined} />
    </div>
  );
});

const TriggerNode = memo(function TriggerNode({ isConnectable }: NodeProps) {
  return (
    <div className="wf-trigger">
      <Zap size={13} /> Trigger payload
      <Handle type="source" position={Position.Right} id="out" isConnectable={isConnectable} />
    </div>
  );
});

function label(text: string, x: number, y: number, className: string) {
  return (
    <EdgeLabelRenderer>
      <div className={cx("wf-label", className)} style={{ transform: `translate(-50%, -50%) translate(${x}px, ${y}px)` }}>{text}</div>
    </EdgeLabelRenderer>
  );
}

function ForwardEdge({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, markerEnd, data }: EdgeProps) {
  const [path, x, y] = getBezierPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition });
  return (
    <>
      <BaseEdge id={id} path={path} markerEnd={markerEnd} interactionWidth={18} />
      {label(String(data?.["text"] ?? ""), x, y, String(data?.["labelClass"] ?? ""))}
    </>
  );
}

function BackEdge({ id, sourceX, sourceY, targetX, targetY, markerEnd, data }: EdgeProps) {
  const drop = 56 + Math.abs(sourceX - targetX) * 0.16 + Math.abs(sourceY - targetY) * 0.1;
  const low = Math.max(sourceY, targetY) + drop;
  const path = `M ${sourceX} ${sourceY} C ${sourceX} ${low}, ${targetX} ${low}, ${targetX} ${targetY}`;
  return (
    <>
      <BaseEdge id={id} path={path} markerEnd={markerEnd} interactionWidth={18} />
      {label(String(data?.["text"] ?? ""), (sourceX + targetX) / 2, (sourceY + targetY) / 8 + low * 0.75, data?.["route"] ? "is-loop" : "is-previous")}
    </>
  );
}

const nodeTypes = { stage: StageNode, trigger: TriggerNode, decision: DecisionNode };
const edgeTypes = { forward: ForwardEdge, back: BackEdge };

function buildEdges(w: Workflow, decided?: Record<string, string>): Edge[] {
  const out: Edge[] = [];
  const marker = { type: MarkerType.ArrowClosed, width: 16, height: 16 };
  const group = (pairs: [string, string][]) => {
    const by = new Map<string, string[]>();
    for (const [name, source] of pairs) by.set(source, [...(by.get(source) ?? []), name]);
    return [...by];
  };
  for (const [id, s] of Object.entries(w.stages)) {
    const deciders = new Set(wf.guardsOf(w, id).map((g) => w.decisions[g.decision]!.from));
    for (const [source, names] of group(Object.entries(s.inputs).sort())) {
      const from = wf.sourceStage(source);
      // The case edge stands for what the deciding stage gives the stage it runs.
      if (from.kind === "stage" && deciders.has(from.stage)) continue;
      const src = from.kind === "payload" ? TRIGGER : from.stage;
      out.push({ id: `in|${src}|${id}`, source: src, sourceHandle: "out", target: id, targetHandle: "in", type: "forward", markerEnd: marker, data: { text: names.join(", "), info: { kind: "input", stage: id, names } satisfies EdgeInfo } });
    }
    if (s.back && w.stages[s.back.to]) {
      const as = Object.entries(w.stages[s.back.to]!.returnInputs).filter(([, src]) => src === wf.previousRef(id)).map(([k]) => k);
      out.push({
        id: `back|${id}`, source: id, sourceHandle: "loop", target: s.back.to, targetHandle: "back", type: "back", className: "wf-edge-loop wf-edge-always", markerEnd: marker,
        data: { text: `always · max ${s.back.maxReturns}${as.length ? ` · as ${as.join(", ")}` : ""}`, route: true, info: { kind: "back", stage: id, names: [] } satisfies EdgeInfo },
      });
    }
    const routed = new Set<string>();
    for (const [v, r] of Object.entries(s.routes).sort()) {
      if (!r.returnTo || !w.stages[r.returnTo]) continue;
      routed.add(r.returnTo);
      const as = Object.entries(w.stages[r.returnTo]!.returnInputs).filter(([, src]) => src === wf.previousRef(id)).map(([k]) => k);
      out.push({
        id: `route|${id}|${v}`, source: id, sourceHandle: "loop", target: r.returnTo, targetHandle: "back", type: "back", className: "wf-edge-loop", markerEnd: marker,
        data: { text: `${v} · max ${r.maxReturns}${as.length ? ` · as ${as.join(", ")}` : ""}`, route: true, info: { kind: "route", stage: id, names: [v] } satisfies EdgeInfo },
      });
    }
  }
  for (const [id, d] of sorted(w.decisions)) {
    const chosen = decided?.[id];
    if (w.stages[d.from]) out.push({ id: `decides|${d.from}|${id}`, source: d.from, sourceHandle: "out", target: id, targetHandle: "in", type: "forward", className: "wf-edge-decides", markerEnd: marker, data: { text: d.field, labelClass: "is-decides", info: { kind: "decides", stage: id, names: [d.field] } satisfies EdgeInfo } });
    for (const [v, c] of sorted(d.cases)) {
      const target = c.to || c.returnTo;
      if (!w.stages[target]) continue;
      const taken = chosen === undefined ? "" : chosen === v ? " is-chosen" : " is-other";
      if (c.to) {
        out.push({ id: `case|${id}|${v}`, source: id, sourceHandle: `case:${v}`, target: c.to, targetHandle: "in", type: "forward", className: `wf-edge-case${taken}`, markerEnd: marker, data: { labelClass: "is-case", text: v, info: { kind: "case", stage: id, names: [v] } satisfies EdgeInfo } });
      } else {
        const as = Object.entries(w.stages[c.returnTo]!.returnInputs).filter(([, src]) => src === wf.previousRef(d.from)).map(([k]) => k);
        out.push({ id: `case|${id}|${v}`, source: id, sourceHandle: "loop", target: c.returnTo, targetHandle: "back", type: "back", className: `wf-edge-loop${taken}`, markerEnd: marker, data: { text: `${v} · max ${c.maxReturns}${as.length ? ` · as ${as.join(", ")}` : ""}`, route: true, info: { kind: "case", stage: id, names: [v] } satisfies EdgeInfo } });
      }
    }
  }
  for (const [id, s] of Object.entries(w.stages)) {
    for (const [source, names] of group(Object.entries(s.returnInputs).sort())) {
      const from = wf.sourceStage(source).stage;
      if (Object.values(w.stages[from]?.routes ?? {}).some((r) => r.returnTo === id)) continue;
      if (w.stages[from]?.back?.to === id) continue;
      const d = wf.decisionAfter(w, from);
      if (d && Object.values(w.decisions[d]!.cases).some((c) => c.returnTo === id)) continue;
      out.push({ id: `prev|${from}|${id}`, source: from, sourceHandle: "loop", target: id, targetHandle: "back", type: "back", className: "wf-edge-previous", markerEnd: marker, data: { text: names.join(", "), info: { kind: "previous", stage: id, names } satisfies EdgeInfo } });
    }
  }
  return out;
}

const fed = (s: WorkflowStage) => Object.values(s.inputs).includes(wf.PAYLOAD);
const middle = (at: number[]) => (at.length ? (Math.min(...at) + Math.max(...at)) / 2 : 0);

function Canvas(p: GraphProps) {
  const flow = useReactFlow();
  const wrap = useRef<HTMLDivElement>(null);
  const editable = !!p.onConnect;
  const auto = useMemo(() => layout(p.workflow), [p.workflow]);
  const [over, setOver] = useState(false);

  const built = useMemo<Node[]>(() => {
    const nodes: Node[] = Object.entries(p.workflow.stages).map(([id, s]) => {
      const g = wf.guardsOf(p.workflow, id);
      return {
        id,
        type: "stage",
        position: p.positions?.[id] ?? auto[id] ?? { x: 0, y: 0 },
        selected: p.selected === id,
        draggable: !!p.onMove,
        deletable: false,
        data: {
          id, agent: s.agent, agentless: agentlessOf(s), entry: p.workflow.entryStage === id, prompt: !!s.prompt.trim(), guard: g.length ? wf.guardText(g) : undefined, switchOn: s.switchOn, routes: s.routes, state: p.states?.[id], dim: !!p.pickable && !p.pickable.includes(id), editable,
        } satisfies StageData,
      };
    });
    for (const [id, d] of sorted(p.workflow.decisions)) {
      nodes.push({
        id,
        type: "decision",
        position: p.positions?.[id] ?? auto[id] ?? { x: 0, y: 0 },
        selected: p.selected === id,
        draggable: !!p.onMove,
        deletable: false,
        data: {
          id, from: d.from, field: d.field, cases: sorted(d.cases), chosen: p.decided?.[id], adding: p.newCase?.decision === id ? { preset: p.newCase.preset, key: p.newCase.key } : undefined, dim: !!p.pickable && !p.pickable.includes(id), editable,
        } satisfies DecisionData,
      });
    }
    if (nodes.length) {
      const at = p.positions?.[TRIGGER] ?? { x: Math.min(...nodes.map((n) => n.position.x)) - 220, y: middle(nodes.filter((n) => p.workflow.stages[n.id] && fed(p.workflow.stages[n.id]!)).map((n) => n.position.y)) + 14 };
      nodes.push({ id: TRIGGER, type: "trigger", position: at, data: {}, draggable: !!p.onMove, deletable: false, selectable: false });
    }
    return nodes;
  }, [p.workflow, p.positions, p.selected, p.states, p.decided, p.pickable, p.newCase, auto, editable]);
  const [nodes, setNodes, onNodesChange] = useNodesState(built);
  useEffect(() => setNodes((old) => built.map((n) => ({ ...n, measured: old.find((o) => o.id === n.id)?.measured }))), [built]);
  // An edge that does nothing when clicked shows no hand.
  const clickable = !!(p.onEdge || p.onEdgeMenu);
  const edges = useMemo(() => buildEdges(p.workflow, p.decided).map((e) => ({ ...e, selectable: clickable })), [p.workflow, p.decided, clickable]);
  // While a link is drawn the pointer is the port's crosshair everywhere, the
  // panels beside the canvas too.
  const linking = useConnection((c) => c.inProgress);
  useEffect(() => {
    const root = wrap.current?.ownerDocument.documentElement;
    root?.classList.toggle("wf-linking", linking);
    return () => root?.classList.remove("wf-linking");
  }, [linking]);
  const count = Object.keys(p.workflow.stages).length + Object.keys(p.workflow.decisions).length;
  const ready = useNodesInitialized();
  // The whole graph shows until the user moves the view.
  const moved = useRef(false);
  const arranged = !Object.keys(p.positions ?? {}).length;
  useEffect(() => {
    if (!ready || !count) return;
    moved.current = false;
    const t = setTimeout(() => void flow.fitView({ ...FIT, duration: 200 }), 30);
    return () => clearTimeout(t);
  }, [p.workflow.name, count, ready, arranged]);
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined;
    const size = new ResizeObserver(() => {
      clearTimeout(t);
      t = setTimeout(() => !moved.current && void flow.fitView(FIT), 60);
    });
    size.observe(wrap.current!);
    return () => {
      clearTimeout(t);
      size.disconnect();
    };
  }, []);

  const latest = useRef(p);
  latest.current = p;
  const point = (e: { clientX: number; clientY: number }) => flow.screenToFlowPosition({ x: e.clientX, y: e.clientY });
  /** A free place right of node `id`, for what was dropped on it: not on
   * top of it, nor of what already follows it. */
  const beside = (id: string, width: number): XY | undefined => {
    const all = flow.getNodes();
    const n = all.find((o) => o.id === id);
    if (!n) return undefined;
    const tall = 90;
    const gap = 24;
    const x = n.position.x + (n.measured?.width ?? WIDTH) + 110;
    const hit = (y: number) =>
      all.some((o) => o.position.x < x + width + gap && o.position.x + (o.measured?.width ?? WIDTH) + gap > x && o.position.y < y + tall + gap && o.position.y + (o.measured?.height ?? tall) + gap > y);
    let y = n.position.y;
    for (let i = 0; i < 60 && hit(y); i++) y += 40;
    return { x, y };
  };
  /** What the palette may drop here. */
  const droppable = (e: DragEvent) => {
    const d = dragged(e);
    if (d?.kind === "agent" && d.fleet === p.agentsOf) return p.onDropAgent && d;
    if (d?.kind === "decision" && d.fleet === p.agentsOf) return p.onDropDecision && d;
    if ((d?.kind === "notify" || d?.kind === "start") && d.fleet === p.agentsOf) return p.onDropAgentless && d;
    return undefined;
  };
  const valid = (c: Connection | Edge) => !p.canConnect || p.canConnect(c.source === TRIGGER ? "" : c.source, c.target, c.sourceHandle === "loop", c.sourceHandle ?? undefined);
  const decision = (id: string) => !!p.workflow.decisions[id];
  const connect = (from: string, to: string, handle: string | null | undefined) => {
    if (decision(from)) p.onCaseConnect?.(from, handle?.startsWith("case:") ? handle.slice(5) : undefined, to, handle === "loop");
    else p.onConnect?.(from, to, handle === "loop");
  };
  return (
    <div
      ref={wrap}
      className={cx("wf-canvas", over && "is-drop")}
      onDragOver={(e: DragEvent) => {
        if (!droppable(e)) return;
        e.preventDefault();
        setOver(true);
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e: DragEvent) => {
        setOver(false);
        const d = droppable(e);
        if (!d) return;
        e.preventDefault();
        const at = point(e);
        // What is laid out for it stays where it is: the drop places one node.
        const loose = flow.getNodes().filter((n) => !p.positions?.[n.id]);
        if (loose.length) p.onMove?.(Object.fromEntries(loose.map((n) => [n.id, n.position])));
        if (d.kind === "agent") return p.onDropAgent?.(d.name, { x: at.x - WIDTH / 2, y: at.y - 30 });
        // On a stage, it decides on that stage's result.
        const on = (e.target as HTMLElement).closest<HTMLElement>(".react-flow__node")?.dataset["id"];
        if (d.kind !== "decision") {
          const target = on && on !== TRIGGER ? on : undefined;
          return p.onDropAgentless?.(d.kind, (target && beside(target, WIDTH)) || { x: at.x - WIDTH / 2, y: at.y - 30 }, target);
        }
        const stage = on && p.workflow.stages[on] ? on : undefined;
        p.onDropDecision?.((stage && beside(stage, DECISION_WIDTH)) || { x: at.x - DECISION_WIDTH / 2, y: at.y - 30 }, stage);
      }}
    >
      <Edit.Provider value={latest}>
      <ReactFlow
        nodes={nodes}
        edges={edges}
        nodeTypes={nodeTypes}
        edgeTypes={edgeTypes}
        onNodesChange={onNodesChange}
        onMoveEnd={(e) => e && (moved.current = true)}
        onNodeDragStop={(_e, _n, moved) => p.onMove?.(Object.fromEntries(moved.map((n) => [n.id, n.position])))}
        onNodeClick={(_e, n) => n.id !== TRIGGER && p.onSelect?.(n.id)}
        onPaneClick={() => p.onSelect?.(undefined)}
        onEdgeClick={(_e, e) => p.onEdge?.(e.data?.["info"] as EdgeInfo)}
        onNodeContextMenu={(e, n) => n.id !== TRIGGER && p.onNodeMenu?.(e, n.id)}
        onEdgeContextMenu={(e, edge) => p.onEdgeMenu?.(e, edge.data?.["info"] as EdgeInfo)}
        onPaneContextMenu={(e) => p.onPaneMenu?.(e as MouseEvent, point(e as MouseEvent))}
        isValidConnection={valid}
        onConnect={(c) => connect(c.source === TRIGGER ? "" : c.source, c.target, c.sourceHandle)}
        onConnectEnd={(e, s) => {
          if (s.isValid || !s.fromNode || s.fromHandle?.type !== "source") return;
          const pt = "changedTouches" in e ? e.changedTouches[0]! : e;
          const el = wrap.current?.ownerDocument.elementFromPoint(pt.clientX, pt.clientY);
          const to = el?.closest<HTMLElement>(".react-flow__node")?.dataset["id"];
          const from = s.fromNode.id === TRIGGER ? "" : s.fromNode.id;
          if (to === s.fromNode.id && !decision(from)) return;
          if (to && to !== TRIGGER) connect(from, to, s.fromHandle.id);
          else if (!to && from && el?.closest(".react-flow__pane") && s.fromHandle.id !== "loop") p.onGrow?.(from, point(pt), e as unknown as MouseEvent, s.fromHandle.id ?? undefined);
        }}
        connectionRadius={28}
        nodesConnectable={editable}
        nodesFocusable={false}
        edgesFocusable={false}
        deleteKeyCode={null}
        selectionKeyCode={null}
        multiSelectionKeyCode={null}
        minZoom={0.2}
        maxZoom={2}
        proOptions={{ hideAttribution: true }}
        fitView
        fitViewOptions={FIT}
      >
        <Background variant={BackgroundVariant.Dots} gap={22} size={1} />
        <Controls showInteractive={false} />
        {count > 8 && <MiniMap pannable zoomable />}
        {p.children}
      </ReactFlow>
      </Edit.Provider>
    </div>
  );
}

export function WorkflowGraph(p: GraphProps) {
  return (
    <ReactFlowProvider>
      <Canvas {...p} />
    </ReactFlowProvider>
  );
}
