// One viewer for the lifetime of a running instance. The map and log streams
// share the GUI bridge with terminals, so batch log updates and bound history.
import { BridgeError, errorText, rpc, rpcStream, type Stream } from "../api/client";
import type { Ref } from "../lib/instance";
import { ApplicationFrames, EMPTY, logLines, STARTING, type Snapshot } from "./messages";
import type { AppNode, LogLine } from "./model";
import { cleanText } from "./shared/clean";
import { isOff } from "./shared/words";

export interface Live extends Snapshot {
  lost?: number;
  unsupported?: boolean;
  contexts: readonly string[];
  trying: boolean;
  busy: Readonly<Record<string, string>>;
  logs: readonly LogLine[];
  loadingLogs: boolean;
  logError?: string;
  droppedLogs: number;
}

const WORK = { start: "Starting", restart: "Restarting", stop: "Stopping", "start-file": "Starting", forget: "Forgetting" };
type Action = keyof typeof WORK;
const MAX_LINES = 4000, MAX_CHARS = 2_000_000;

/** Keep the newest lines across all the containers. A fresh tail replaces
 * the old one from that node, including after a restart or a tab switch. */
export function recent(lines: LogLine[]): LogLine[] {
  lines.sort((a, b) => a.time - b.time);
  let from = lines.length, room = MAX_CHARS;
  while (from && lines.length - from < MAX_LINES && (room -= lines[from - 1]!.text.length) >= 0) from--;
  return from ? lines.slice(from) : lines;
}

interface Follow {
  stream: Stream;
  first: boolean;
  ended: boolean;
  since?: number;
  restarts?: number;
  status: string;
  error?: string;
}

export class ApplicationWatch {
  private value: Live = {
    app: EMPTY, sources: STARTING, contexts: [], trying: false, busy: {},
    logs: [], loadingLogs: false, droppedLogs: 0,
  };
  private listeners = new Set<() => void>();
  private stream?: Stream;
  private retry?: ReturnType<typeof setTimeout>;
  private delay = 1000;
  private online = false;
  private wanted: readonly string[] = [];
  private following = new Map<string, Follow>();
  private pending: LogLine[] = [];
  private replace = new Set<string>();
  private dropped = 0;
  private flush?: ReturnType<typeof setTimeout>;
  private quiet?: ReturnType<typeof setTimeout>;

  constructor(private readonly ref: Ref) {}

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
      this.follow();
    });
    this.stream = stream;
    const end = (err?: unknown) => {
      if (this.stream !== stream) return;
      this.stream = undefined;
      this.stopLogs();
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

  /** Check the latest snapshot again after any confirmation dialog. */
  async act(action: Action, target: string): Promise<void> {
    const { busy, sources, app } = this.value;
    if (!this.ready || Object.hasOwn(busy, target)) return;
    const available = action === "start-file" ? sources.files?.some((f) => f.path === target && f.canStart)
      : action === "forget" ? app.groups.some((g) => g.id === target && g.canForget)
      : app.nodes.some((n) => n.id === target && n.actions?.includes(action));
    if (!available) return;
    this.update({ busy: { ...busy, [target]: WORK[action] } });
    try {
      await rpc("ApplicationAction", { ...this.ref, action, target }, { timeoutMs: action === "start-file" ? 180_000 : 60_000 });
    } finally {
      const { [target]: _done, ...remaining } = this.value.busy;
      this.update({ busy: remaining });
    }
  }

  requestLogs = (ids: readonly string[]) => {
    this.wanted = ids;
    this.follow();
  };

  retryLogs = () => {
    this.stopLogs();
    this.follow();
  };

  private stopLogs() {
    for (const f of this.following.values()) f.stream.cancel();
    this.following.clear();
    clearTimeout(this.flush);
    clearTimeout(this.quiet);
    this.flush = undefined;
    this.pending = [];
    this.replace.clear();
    this.dropped = 0;
  }

  private follow() {
    if (!this.ready || !this.wanted.length) {
      this.stopLogs();
      return;
    }
    const nodes = new Map(this.value.app.nodes.map((n) => [n.id, n]));
    const want = new Set(this.wanted.filter((id) => nodes.get(id)?.actions?.includes("logs")));
    let changed = false;
    for (const [id, f] of this.following) {
      const n = nodes.get(id);
      if (want.has(id) && n && !this.restarted(f, n)) continue;
      this.following.delete(id);
      f.stream.cancel();
      changed = true;
    }
    const tail = Math.min(500, Math.max(20, Math.floor(MAX_LINES / want.size)));
    for (const id of want) {
      if (this.following.has(id)) continue;
      this.startLog(nodes.get(id)!, tail);
      changed = true;
    }
    if (changed) {
      this.update({ loadingLogs: true, logError: undefined, droppedLogs: 0 });
      // An empty tail may be silent until the first line is written.
      clearTimeout(this.quiet);
      this.quiet = setTimeout(() => {
        if (this.value.loadingLogs) this.update({ loadingLogs: false });
      }, 1500);
      this.batch();
    }
  }

  private restarted(f: Follow, n: AppNode): boolean {
    return !isOff(n.status) && (n.restarts !== f.restarts ||
      (f.ended && (n.status !== f.status || n.since !== f.since)));
  }

  private startLog(n: AppNode, tail: number) {
    const id = n.id;
    const stream = rpcStream("ApplicationLogs", { ...this.ref, node: id, follow: true, tail }, (reply) => {
      if (this.following.get(id) !== f) return;
      if (f.first) this.replace.add(id);
      f.first = false;
      this.dropped += reply.dropped;
      for (const l of logLines(reply)) if (l.node === id) this.pending.push(l);
      if (this.pending.length > MAX_LINES) this.pending = recent(this.pending);
      this.batch();
    });
    const f: Follow = { stream, first: true, ended: false, since: n.since, restarts: n.restarts, status: n.status };
    this.following.set(id, f);
    const end = (err?: unknown) => {
      if (this.following.get(id) !== f) return;
      f.ended = true;
      if (err) f.error = `${n.name}: ${cleanText(errorText(err))}`;
      this.batch();
    };
    void stream.done.then(() => end(), end);
  }

  private batch() {
    this.flush ??= setTimeout(() => {
      this.flush = undefined;
      const following = [...this.following.values()];
      const keep = this.value.logs.filter((l) => this.following.has(l.node) && !this.replace.has(l.node));
      const logs = recent(keep.concat(this.pending.filter((l) => this.following.has(l.node))));
      this.pending = [];
      this.replace.clear();
      this.update({
        logs, droppedLogs: this.value.droppedLogs + this.dropped,
        loadingLogs: this.value.loadingLogs && !logs.length && following.some((f) => f.first && !f.ended),
        logError: following.find((f) => f.error)?.error,
      });
      this.dropped = 0;
    }, 60);
  }
}
