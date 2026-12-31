// One viewer for the lifetime of a running instance. The map and log streams
// share the GUI bridge with terminals, so batch log updates and bound history.
import { BridgeError, errorText, rpc, rpcStream, type RpcOptions, type Stream } from "../api/client";
import type { ApplicationLogsReply } from "../api/proto.gen";
import type { Ref } from "../lib/instance";
import { ApplicationFrames, EMPTY, logLines, STARTING, type Snapshot } from "./messages";
import type { AppNode, ForwardedPort, Kind, LogLine } from "./model";
import { cleanText } from "./shared/clean";
import { isOff } from "./shared/words";

export interface Live extends Snapshot {
  lost?: number;
  unsupported?: boolean;
  contexts: readonly string[];
  trying: boolean;
  changingTelemetry?: boolean;
  busy: Readonly<Record<string, string>>;
  forwards: readonly ForwardedPort[];
  logNodes: readonly string[];
  logs: readonly LogLine[];
  loadingLogs: boolean;
  pollingLogs?: boolean;
  logError?: string;
  droppedLogs: number;
}

const WORK = {
  start: "Starting", restart: "Restarting", stop: "Stopping", "start-file": "Starting", forget: "Forgetting",
  "start-cluster": "Starting cluster", "set-kind": "Saving type",
};
type Action = keyof typeof WORK;
interface ActionOptions { actionToken?: string; kind?: Kind; product?: string }
export const MAX_LINES = 4000;
const MAX_CHARS = 2_000_000;
// One observer accepts 128 log streams. Allow two full-size viewers per
// instance. Larger selections read finite tails in small batches.
const MAX_FOLLOWS = 64;

/** Keep the newest lines across all the containers. A fresh tail replaces
 * the old one from that node, including after a restart or a tab switch. */
export function recent(lines: LogLine[]): LogLine[] {
  lines.sort((a, b) => a.time - b.time);
  let from = lines.length, room = MAX_CHARS;
  while (from && lines.length - from < MAX_LINES && (room -= lines[from - 1]!.text.length) >= 0) from--;
  return from ? lines.slice(from) : lines;
}

/** Limit the burst between paints too. Only drops before the first paint
 * are losses, rolling old lines out of the displayed history is expected. */
class LogBatch {
  lines: LogLine[] = [];
  dropped = 0;
  private chars = 0;

  add(node: string, reply: ApplicationLogsReply) {
    this.dropped += reply.dropped;
    for (const l of logLines(reply)) {
      if (l.node !== node) continue;
      this.lines.push(l);
      this.chars += l.text.length;
    }
    // Leave headroom so a busy stream doesn't sort the tail on every line.
    if (this.lines.length >= MAX_LINES * 2 || this.chars >= MAX_CHARS * 2) this.trim();
  }

  keep(lines: LogLine[]) {
    this.lines = lines;
    this.chars = lines.reduce((n, l) => n + l.text.length, 0);
  }

  trim() {
    if (this.lines.length <= MAX_LINES && this.chars <= MAX_CHARS) return;
    const kept = recent(this.lines);
    this.dropped += this.lines.length - kept.length;
    this.keep(kept);
  }
}

/** Match each occurrence once. Equal timestamps can be shared by several
 * containers and by repeated lines in a burst. */
export function logMatches(before: readonly LogLine[], sameRun = true) {
  const byTime = new Map<number, LogLine[]>();
  for (const l of before) {
    const same = byTime.get(l.time) ?? [];
    same.push(l);
    byTime.set(l.time, same);
  }
  return (l: LogLine) => {
    const same = byTime.get(l.time);
    const index = same?.findIndex((old) => old.node === l.node && old.text === l.text && old.level === l.level
      && old.traceId === l.traceId && old.cut === l.cut && (!sameRun || old.previous === l.previous));
    if (index !== undefined && index >= 0) return same!.splice(index, 1)[0];
  };
}

/** Preserve scroll anchors while a polled log is paused. */
export function reuseLines(before: readonly LogLine[], lines: readonly LogLine[]): readonly LogLine[] {
  if (!before.length || !lines.length) return lines;
  const match = logMatches(before);
  const next = lines.map((l) => match(l) ?? l);
  return next.length === before.length && next.every((l, i) => l === before[i]) ? before : next;
}

type Run = Pick<AppNode, "actionToken" | "since" | "restarts" | "status">;

interface Follow extends Run {
  stream: Stream;
  first: boolean;
  ended: boolean;
  error?: string;
}

interface Poll {
  runs: Map<string, Run>;
  active: Map<string, Stream>;
  errors: Map<string, string>;
  timer?: ReturnType<typeof setTimeout>;
}

interface Forward {
  target: ForwardedPort;
  actionToken?: string;
  stream: Stream;
}

export function canForward(n: AppNode, port: number): boolean {
  return Number.isInteger(port) && port > 0 && port <= 65535 && !!n.actions?.includes("forward")
    && !!n.forwardable?.includes(port) && !n.published?.includes(port) && !isOff(n.status);
}

export type ApplicationRef = Ref & Pick<RpcOptions, "target">;

/** Some daemon versions can draw a map but lack individual calls. */
export function applicationError(error: unknown, feature = "this Application action"): string {
  return error instanceof BridgeError && error.code === "Unimplemented"
    ? `This daemon does not support ${feature}. Update the Fleet daemon.`
    : cleanText(errorText(error));
}

export class ApplicationWatch {
  private value: Live = {
    app: EMPTY, sources: STARTING, contexts: [], trying: false, busy: {}, forwards: [],
    logNodes: [], logs: [], loadingLogs: false, droppedLogs: 0,
  };
  private listeners = new Set<() => void>();
  private stream?: Stream;
  private retry?: ReturnType<typeof setTimeout>;
  private delay = 1000;
  private online = false;
  private following = new Map<string, Follow>();
  private forwards = new Set<Forward>();
  private maxFollows = MAX_FOLLOWS;
  private poll?: Poll;
  private pending = new LogBatch();
  private replace = new Set<string>();
  private flush?: ReturnType<typeof setTimeout>;
  private quiet?: ReturnType<typeof setTimeout>;

  private readonly ref: Ref;
  private readonly target: RpcOptions["target"];

  constructor({ target, ...ref }: ApplicationRef) {
    this.ref = ref;
    this.target = target;
  }

  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => { this.listeners.delete(fn); };
  };
  get = () => this.value;
  private update(changes: Partial<Live>) {
    this.value = { ...this.value, ...changes };
    for (const fn of this.listeners) fn();
  }

  /** Called only for a visible panel. Disconnects preserve the last picture. */
  attach(connected: boolean) {
    this.online = connected;
    if (connected) this.refresh();
    else this.update({ lost: this.value.lost ?? Date.now(), trying: false });
    return () => {
      this.online = false;
      this.cancel();
      this.stopForwards();
    };
  }

  private cancel() {
    clearTimeout(this.retry);
    this.stream?.cancel();
    this.stream = undefined;
    this.stopLogs();
  }

  refresh = () => {
    if (!this.online) return;
    this.cancel();
    this.update({ trying: true, unsupported: false });
    const frames = new ApplicationFrames();
    const stream = rpcStream("WatchApplication", { ...this.ref, contexts: [...this.value.contexts] }, (frame) => {
      if (this.stream !== stream) return;
      const next = frames.receive(frame);
      if (!next) return;
      this.delay = 1000;
      // While a helper is being replaced it has no fresh map to offer yet.
      if (next.sources.helper !== "ready" && !next.app.nodes.length) next.app = this.value.app;
      this.update({ ...next, lost: undefined, trying: false });
      this.checkForwards();
      this.follow();
    }, { target: this.target });
    this.stream = stream;
    const end = (err?: unknown) => {
      if (this.stream !== stream) return;
      this.stream = undefined;
      this.stopLogs();
      this.stopForwards();
      const code = err instanceof BridgeError ? err.code : "";
      if (code === "Unimplemented") {
        this.update({ unsupported: true, trying: false, lost: undefined });
      } else if (!err || ["Unavailable", "Canceled", "DeadlineExceeded"].includes(code)) {
        this.update({ lost: this.value.lost ?? Date.now(), trying: false });
        this.retry = setTimeout(this.refresh, this.delay);
        this.delay = Math.min(15_000, 2 * this.delay);
      } else {
        this.update({ sources: { ...this.value.sources, helper: "failed", detail: cleanText(errorText(err)) }, trying: false, lost: undefined });
      }
    };
    void stream.done.then(() => end(), end);
  };

  toggleContext = (context: string) => {
    if (!this.online || !context) return;
    const contexts = new Set(this.value.contexts);
    if (!contexts.delete(context)) contexts.add(context);
    this.update({ contexts: [...contexts] });
    this.refresh();
  };

  get ready(): boolean {
    const v = this.value;
    return this.online && !!this.stream && !v.trying && !v.lost && !v.unsupported && v.sources.helper === "ready";
  }

  /** WatchApplication starts collection. Only an explicit user choice changes
   * that preference. All viewers learn the new state from the watch. */
  async setTelemetry(enabled: boolean) {
    const { sources, changingTelemetry } = this.value;
    if (!this.ready || changingTelemetry || !sources.telemetry || enabled === (sources.telemetry !== "off")) return;
    this.update({ changingTelemetry: true });
    try {
      await rpc("SetApplicationTelemetry", { ...this.ref, enabled }, { timeoutMs: 15_000, target: this.target });
    } finally {
      this.update({ changingTelemetry: false });
    }
  }

  /** Use the version from the click that opened the dialog or menu. A new
   * workload can take the same name while the user is deciding. */
  async act(action: Action, target: string, options: ActionOptions = {}): Promise<void> {
    const { busy, sources, app } = this.value;
    if (!this.ready) return;
    let key = target;
    if (action === "start-file") {
      if (!sources.files?.some((f) => f.path === target && f.canStart)) return;
    } else if (action === "forget") {
      if (!app.groups.some((g) => g.id === target && g.canForget)) return;
    } else if (action === "start-cluster") {
      const cluster = sources.clusters?.find((c) => c.name === target && c.state === "off" && c.canStart && !c.starting);
      if (!cluster) return;
      if (cluster.actionToken !== options.actionToken) throw new Error("The cluster changed. Check it and try again.");
      key = `cluster-${cluster.name}`;
    } else {
      const node = app.nodes.find((n) => n.id === target);
      if (!node?.actions?.includes(action)) return;
      if (node.actionToken !== options.actionToken) throw new Error("The workload changed. Check its details and try again.");
    }
    if (Object.hasOwn(busy, key)) return;
    this.update({ busy: { ...busy, [key]: WORK[action] } });
    try {
      const timeoutMs = action === "start-cluster" ? 300_000 : action === "start-file" ? 180_000 : 60_000;
      await rpc("ApplicationAction", { ...this.ref, action, target, ...options }, { timeoutMs, target: this.target });
    } finally {
      const { [key]: _done, ...remaining } = this.value.busy;
      this.update({ busy: remaining });
    }
  }

  /** One stream keeps one loopback listener alive in the instance. Keep it
   * across detail and log tab changes, never across instances or windows. */
  async forward(node: string, port: number, actionToken?: string, onReady?: (instancePort: number) => void) {
    const n = this.value.app.nodes.find((n) => n.id === node);
    if (!this.ready || !n || !canForward(n, port)) return;
    if (n.actionToken !== actionToken) throw new Error("The workload changed. Check its details and try again.");
    if (this.value.forwards.some((f) => f.node === node && f.port === port)) return;
    const stream = rpcStream("ApplicationForward", { ...this.ref, node, port, actionToken }, (reply) => {
      if (!this.forwards.has(f) || f.target.instancePort) return;
      if (!Number.isInteger(reply.port) || reply.port < 1 || reply.port > 65535) {
        stream.cancel();
        return;
      }
      f.target = { node, port, instancePort: reply.port };
      this.publishForwards();
      onReady?.(reply.port);
    }, { target: this.target });
    const f: Forward = { stream, target: { node, port }, actionToken };
    this.forwards.add(f);
    this.publishForwards();
    try {
      await stream.done;
      if (this.forwards.has(f) && !f.target.instancePort) throw new Error("The forward ended before a port was available.");
    } finally {
      if (this.forwards.delete(f)) this.publishForwards();
    }
  }

  closeForward = (node: string, port: number) => {
    for (const f of this.forwards) {
      if (f.target.node === node && f.target.port === port) this.release(f);
    }
  };

  private publishForwards() {
    this.update({ forwards: Array.from(this.forwards, (f) => f.target) });
  }

  private release(f: Forward) {
    this.forwards.delete(f);
    f.stream.cancel();
    this.publishForwards();
  }

  private stopForwards() {
    if (!this.forwards.size) return;
    for (const f of this.forwards) f.stream.cancel();
    this.forwards.clear();
    this.publishForwards();
  }

  private checkForwards() {
    for (const f of this.forwards) {
      const n = this.value.app.nodes.find((n) => n.id === f.target.node);
      if (!this.ready || !n || n.actionToken !== f.actionToken || !canForward(n, f.target.port)) this.release(f);
    }
  }

  requestLogs = (ids: readonly string[]) => {
    this.update({ logNodes: ids });
    this.follow();
  };

  retryLogs = () => {
    this.stopLogs();
    this.follow();
  };

  private stopLogs() {
    if (this.poll) {
      clearTimeout(this.poll.timer);
      for (const stream of this.poll.active.values()) stream.cancel();
      this.poll = undefined;
    }
    for (const f of this.following.values()) f.stream.cancel();
    this.following.clear();
    clearTimeout(this.flush);
    clearTimeout(this.quiet);
    this.flush = undefined;
    this.pending = new LogBatch();
    this.replace.clear();
  }

  private follow() {
    if (!this.ready || !this.value.logNodes.length) {
      this.stopLogs();
      return;
    }
    const nodes = new Map(this.value.app.nodes.map((n) => [n.id, n]));
    const want = new Set(this.value.logNodes.filter((id) => nodes.get(id)?.actions?.includes("logs")));
    if (!want.size) {
      // SDK-only selections read history, with no Docker tail or retry.
      this.stopLogs();
      const { logs, loadingLogs, pollingLogs, logError, droppedLogs } = this.value;
      if (logs.length || loadingLogs || pollingLogs || logError || droppedLogs) {
        this.update({ logs: [], loadingLogs: false, pollingLogs: false, logError: undefined, droppedLogs: 0 });
      }
      return;
    }
    if (want.size > this.maxFollows) {
      const poll = this.poll;
      if (poll?.runs.size === want.size && [...want].every((id) => poll.runs.has(id))) {
        // A busy project may restart several containers during one pass.
        // Retire their old tails without restarting the whole queue.
        const replaced = new Set<string>();
        for (const [id, run] of poll.runs) {
          const n = nodes.get(id)!;
          if (!this.restarted(run, n)) continue;
          replaced.add(id);
          poll.runs.set(id, n);
          poll.active.get(id)?.cancel();
          poll.errors.delete(id);
        }
        if (replaced.size) this.update({
          logs: this.value.logs.filter((l) => !replaced.has(l.node)),
          logError: poll.errors.values().next().value,
        });
        return;
      }
      this.stopLogs();
      this.poll = { runs: new Map([...want].map((id) => [id, nodes.get(id)!])), active: new Map(), errors: new Map() };
      this.update({ loadingLogs: true, pollingLogs: true, logError: undefined, droppedLogs: 0 });
      void this.readTails(this.poll);
      return;
    }
    if (this.poll) this.stopLogs();
    let changed = false;
    for (const [id, f] of this.following) {
      const n = nodes.get(id);
      if (want.has(id) && n && !this.restarted(f, n)) continue;
      this.following.delete(id);
      this.replace.delete(id);
      f.stream.cancel();
      changed = true;
    }
    // The helper may see a pod restart before the map does. Discard the old
    // subscription's queued lines before a fresh tail reuses the same node ID.
    if (changed) this.pending.keep(this.pending.lines.filter((l) => this.following.has(l.node)));
    const tail = Math.min(500, Math.max(20, Math.floor(MAX_LINES / want.size)));
    for (const id of want) {
      if (this.following.has(id)) continue;
      this.startLog(nodes.get(id)!, tail);
      changed = true;
    }
    if (changed) {
      this.update({ loadingLogs: true, pollingLogs: false, logError: undefined, droppedLogs: 0 });
      // An empty tail may be silent until the first line is written.
      clearTimeout(this.quiet);
      this.quiet = setTimeout(() => {
        if (this.value.loadingLogs) this.update({ loadingLogs: false });
      }, 1500);
      this.batch();
    }
  }

  private async readTails(poll: Poll) {
    const tail = Math.max(1, Math.floor(MAX_LINES / poll.runs.size));
    const queue = poll.runs.entries(), started = new Map<string, Run>();
    const batch = new LogBatch();
    const read = async () => {
      while (this.poll === poll) {
        const next = queue.next();
        if (next.done) return;
        const [node, run] = next.value;
        started.set(node, run);
        const stream = rpcStream("ApplicationLogs", { ...this.ref, node, follow: false, tail }, (reply) => {
          if (this.poll === poll) batch.add(node, reply);
        }, { timeoutMs: 10_000, target: this.target });
        poll.active.set(node, stream);
        try {
          await stream.done;
          poll.errors.delete(node);
        } catch (e) {
          if (poll.runs.get(node) !== run) continue;
          const name = this.value.app.nodes.find((n) => n.id === node)?.name;
          poll.errors.set(node, `${name ?? "Logs"}: ${applicationError(e, "Application logs")}`);
        } finally {
          poll.active.delete(node);
        }
      }
    };
    await Promise.all(Array.from({ length: 8 }, read));
    if (this.poll !== poll) return;
    batch.keep(batch.lines.filter((l) => started.get(l.node) === poll.runs.get(l.node)));
    batch.trim();
    const logs = reuseLines(this.value.logs, recent(batch.lines));
    this.update({ logs, loadingLogs: false, logError: poll.errors.values().next().value, droppedLogs: batch.dropped });
    if (this.poll === poll) poll.timer = setTimeout(() => void this.readTails(poll), 3000);
  }

  private restarted(f: Run & { ended?: boolean }, n: AppNode): boolean {
    // A manual Docker restart can leave RestartCount at zero and the
    // helper's stream open. Only a fresh tail labels the previous attempt.
    if (n.actionToken !== f.actionToken) return true;
    if (isOff(n.status)) return false;
    if (n.restarts !== f.restarts || isOff(f.status)) return true;
    if (!n.actionToken && n.status === "running" && f.status === "running" && n.since !== f.since) return true;
    return !!f.ended && (n.status !== f.status || n.since !== f.since);
  }

  private startLog(n: AppNode, tail: number) {
    const id = n.id;
    // A quiet replacement might never send a first message.
    this.replace.add(id);
    const stream = rpcStream("ApplicationLogs", { ...this.ref, node: id, follow: true, tail }, (reply) => {
      if (this.following.get(id) !== f) return;
      f.first = false;
      this.pending.add(id, reply);
      this.batch();
    }, { target: this.target });
    const f: Follow = { stream, first: true, ended: false, actionToken: n.actionToken, since: n.since, restarts: n.restarts, status: n.status };
    this.following.set(id, f);
    const end = (err?: unknown) => {
      if (this.following.get(id) !== f) return;
      // Other viewers share the helper. A helper left in the instance by
      // an earlier build can also have a smaller limit than its daemon.
      if (this.following.size > 8 && err instanceof BridgeError &&
        (err.code === "ResourceExhausted" || (err.code === "FailedPrecondition" && /too many application requests/i.test(err.message)))) {
        this.maxFollows = 8;
        this.follow();
        return;
      }
      f.ended = true;
      if (err) f.error = `${n.name}: ${applicationError(err, "Application logs")}`;
      this.batch();
    };
    void stream.done.then(() => end(), end);
  }

  private batch() {
    this.flush ??= setTimeout(() => {
      this.flush = undefined;
      const following = [...this.following.values()];
      const keep = this.value.logs.filter((l) => this.following.has(l.node) && !this.replace.has(l.node));
      const batch = this.pending;
      this.pending = new LogBatch();
      batch.trim();
      const logs = recent(keep.concat(batch.lines));
      this.replace.clear();
      this.update({
        logs, droppedLogs: this.value.droppedLogs + batch.dropped,
        loadingLogs: this.value.loadingLogs && !logs.length && following.some((f) => f.first && !f.ended),
        logError: following.find((f) => f.error)?.error,
      });
    }, 60);
  }
}
