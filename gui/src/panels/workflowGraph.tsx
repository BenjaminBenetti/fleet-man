// A workflow drawn as a graph. Results flow left to right; a decision sits
// right of the stage whose result it reads, one way out per case, and a way
// back is an arc underneath.
import {
  Background, BackgroundVariant, BaseEdge, Controls, EdgeLabelRenderer, getBezierPath, Handle, MarkerType, MiniMap, Position, ReactFlow, ReactFlowProvider,
  useNodesInitialized, useNodesState, useReactFlow, type Connection, type Edge, type EdgeProps, type Node, type NodeProps,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { ArrowRight, Bot, CornerDownLeft, FileText, Flag, GitFork, Plus, Split, Zap } from "lucide-react";
import { memo, useEffect, useMemo, useRef, useState, type DragEvent, type MouseEvent, type ReactNode } from "react";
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
const FIT = { padding: { x: 36, top: 36, bottom: 72 }, maxZoom: 1 };

export interface EdgeInfo {
  kind: "input" | "previous" | "route" | "case" | "decides";
  /** What the edge belongs to: the stage that reads, the stage whose own
   * route it is, or the decision whose case or input it is. */
  stage: string;
  names: string[];
}

export interface GraphProps {
  workflow: Workflow;
  positions?: Record<string, XY>;
  selected?: string;
  states?: Record<string, { state: string; rounds: number }>;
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
  /** A connection was dropped on the canvas. */
  onGrow?: (from: string, at: XY, e: MouseEvent) => void;
  /** The fleet whose agents can be dropped. */
  agentsOf?: string;
  onDropAgent?: (agent: string, at: XY) => void;
  onNodeMenu?: (e: MouseEvent, stage: string) => void;
  onEdgeMenu?: (e: MouseEvent, edge: EdgeInfo) => void;
  onPaneMenu?: (e: MouseEvent, at: XY) => void;
  onEdge?: (edge: EdgeInfo) => void;
  children?: ReactNode;
}

interface StageData extends Record<string, unknown> {
  id: string;
  agent: string;
  entry: boolean;
  prompt: boolean;
  guard?: string;
  switchOn: string;
  routes: Workflow["stages"][string]["routes"];
  state?: { state: string; rounds: number };
  dim: boolean;
  editable: boolean;
}

interface DecisionData extends Record<string, unknown> {
  id: string;
  from: string;
  field: string;
  cases: [string, WorkflowCase][];
  chosen?: string;
  dim: boolean;
  editable: boolean;
}

const heightOf = (cases: number) => 62 + (cases ? 22 + cases * 22 : 0);
const sorted = <T,>(o: Record<string, T>) => Object.entries(o).sort(([a], [b]) => (a < b ? -1 : 1));

/** Where each stage and decision goes when nobody moved it. */
export function layout(w: Workflow): Record<string, XY> {
  const out: Record<string, XY> = {};
  // A stage a decision leads to sits in the row of its case, so case edges
  // do not cross.
  const rank = (id: string) => {
    const g = wf.guardOf(w, id);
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
  const cases = Object.entries(data.routes).sort(([a], [b]) => (a < b ? -1 : 1));
  const st = data.state?.state ?? "";
  return (
    <div className={cx("wf-node", selected && "is-selected", data.dim && "is-dim", st && `is-${st}`)}>
      <Handle type="target" position={Position.Left} id="in" isConnectable={data.editable} />
      <div className="wf-head">
        <span className="wf-mark">{st === "running" || st === "creating" || st === "recovering" ? <Spinner size={13} /> : <Bot size={14} />}</span>
        <span className="grow">
          <b className="truncate">{data.id}</b>
          <small className="truncate">{data.agent}</small>
        </span>
        {data.prompt && <span className="wf-tag" data-tip="Has instructions of its own"><FileText size={11} /></span>}
        {data.entry && <span className="wf-tag" data-tip="Entry stage"><Zap size={11} /></span>}
        {!!data.state && data.state.rounds > 1 && <span className="wf-tag" data-tip={`${data.state.rounds} visits`}>×{data.state.rounds}</span>}
      </div>
      {st && <div className="wf-state">{st}</div>}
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
      <Handle type="source" position={Position.Bottom} id="loop" isConnectable={data.editable} className="wf-loop" style={{ left: "68%" }} data-tip={data.editable ? "Drag to an earlier stage to loop back" : undefined} />
      <Handle type="target" position={Position.Bottom} id="back" isConnectable={data.editable} className="wf-back" style={{ left: "32%" }} />
    </div>
  );
});

const caseKind = (c: WorkflowCase) => (c.to ? "is-to" : c.returnTo ? "is-loop" : `is-${c.finish}`);

const DecisionNode = memo(function DecisionNode({ data, selected }: NodeProps<Node<DecisionData>>) {
  return (
    <div className={cx("wf-node wf-decision", selected && "is-selected", data.dim && "is-dim", data.chosen !== undefined && "is-decided")}>
      <Handle type="target" position={Position.Left} id="in" isConnectable={false} />
      <div className="wf-head">
        <span className="wf-mark"><Split size={14} /></span>
        <span className="grow">
          <b className="truncate">{data.id}</b>
          <small className="truncate">{data.from ? `${data.from} sets ${data.field}` : "decides on no stage"}</small>
        </span>
      </div>
      <div className="wf-cases">
        {data.cases.map(([v, c]) => (
          <div key={v} className={cx("wf-case", caseKind(c), data.chosen === v && "is-chosen")} data-tip={c.meaning || undefined}>
            <span className="truncate">{v}</span>
            <span className="truncate">
              {c.to ? <><ArrowRight size={11} /> {c.to}</> : c.returnTo ? <><CornerDownLeft size={11} /> {c.returnTo} · max {c.maxReturns}</> : <><Flag size={11} /> {c.finish.replace("_", " ")}</>}
            </span>
            {c.to && <Handle type="source" position={Position.Right} id={`case:${v}`} isConnectable={data.editable} data-tip={data.editable ? "Drag to another stage to change where it goes" : undefined} />}
          </div>
        ))}
        {data.cases.length === 0 && <div className="wf-case is-empty"><span className="faint">no cases yet</span></div>}
        {data.editable && (
          <div className="wf-case is-new">
            <span><Plus size={11} /> case</span>
            <span className="faint">drag to a stage</span>
            <Handle type="source" position={Position.Right} id="new" isConnectable data-tip="Drag to the stage this new case should run" />
          </div>
        )}
      </div>
      <Handle type="source" position={Position.Bottom} id="loop" isConnectable={data.editable} className="wf-loop" style={{ left: "68%" }} data-tip={data.editable ? "Drag to this stage or an earlier one to go back" : undefined} />
    </div>
  );
});

const TriggerNode = memo(function TriggerNode() {
  return (
    <div className="wf-trigger">
      <Zap size={13} /> Trigger payload
      <Handle type="source" position={Position.Right} id="out" />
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
    const guard = wf.guardOf(w, id);
    const decider = guard && w.decisions[guard.decision]!.from;
    for (const [source, names] of group(Object.entries(s.inputs).sort())) {
      const from = wf.sourceStage(source);
      // The case edge stands for what the deciding stage gives the stage it runs.
      if (from.kind === "stage" && from.stage === decider) continue;
      const src = from.kind === "payload" ? TRIGGER : from.stage;
      out.push({ id: `in|${src}|${id}`, source: src, sourceHandle: "out", target: id, targetHandle: "in", type: "forward", markerEnd: marker, data: { text: names.join(", "), info: { kind: "input", stage: id, names } satisfies EdgeInfo } });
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
      const g = wf.guardOf(p.workflow, id);
      return {
        id,
        type: "stage",
        position: p.positions?.[id] ?? auto[id] ?? { x: 0, y: 0 },
        selected: p.selected === id,
        draggable: !!p.onMove,
        deletable: false,
        data: {
          id, agent: s.agent, entry: p.workflow.entryStage === id, prompt: !!s.prompt.trim(), guard: g && `${g.decision} is ${g.cases.join(" or ")}`, switchOn: s.switchOn, routes: s.routes, state: p.states?.[id], dim: !!p.pickable && !p.pickable.includes(id), editable,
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
        data: { id, from: d.from, field: d.field, cases: sorted(d.cases), chosen: p.decided?.[id], dim: !!p.pickable && !p.pickable.includes(id), editable } satisfies DecisionData,
      });
    }
    if (nodes.length) {
      const at = p.positions?.[TRIGGER] ?? { x: Math.min(...nodes.map((n) => n.position.x)) - 220, y: middle(nodes.filter((n) => p.workflow.stages[n.id] && fed(p.workflow.stages[n.id]!)).map((n) => n.position.y)) + 14 };
      nodes.push({ id: TRIGGER, type: "trigger", position: at, data: {}, draggable: !!p.onMove, deletable: false, selectable: false });
    }
    return nodes;
  }, [p.workflow, p.positions, p.selected, p.states, p.decided, p.pickable, auto, editable]);
  const [nodes, setNodes, onNodesChange] = useNodesState(built);
  useEffect(() => setNodes((old) => built.map((n) => ({ ...n, measured: old.find((o) => o.id === n.id)?.measured }))), [built]);
  const edges = useMemo(() => buildEdges(p.workflow, p.decided), [p.workflow, p.decided]);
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

  const point = (e: { clientX: number; clientY: number }) => flow.screenToFlowPosition({ x: e.clientX, y: e.clientY });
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
        const d = dragged(e);
        if (!p.onDropAgent || d?.kind !== "agent" || d.fleet !== p.agentsOf) return;
        e.preventDefault();
        setOver(true);
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e: DragEvent) => {
        setOver(false);
        const d = dragged(e);
        if (d?.kind !== "agent" || d.fleet !== p.agentsOf) return;
        e.preventDefault();
        const at = point(e);
        p.onDropAgent?.(d.name, { x: at.x - WIDTH / 2, y: at.y - 30 });
      }}
    >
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
          else if (!to && from && el?.closest(".react-flow__pane") && s.fromHandle.id !== "loop") p.onGrow?.(from, point(pt), e as unknown as MouseEvent);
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
