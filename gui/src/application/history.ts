// Only visible details ask for history. WatchApplication remains the source
// of current measurements and collection state, even with no detail open.
import { createContext, useContext, useEffect, useMemo, useSyncExternalStore } from "react";
import { BridgeError, rpc } from "../api/client";
import { logLines, tracesOf } from "./messages";
import type { LogLine, Trace } from "./model";
import { applicationError, logMatches, MAX_LINES, recent, reuseLines, type ApplicationRef } from "./streams";

export interface HistoryQuery {
  /** Connections need individual calls, including steps beyond a list preview. */
  kind?: "traces" | "calls" | "logs";
  nodes?: readonly string[];
  text?: string;
  errorsOnly?: boolean;
  slowest?: boolean;
  traceId?: string;
  since?: number;
  until?: number;
  limit?: number;
}

interface Page {
  traces: readonly Trace[];
  lines: readonly LogLine[];
  /** Scope totals before paging. Only matching applies the current filters. */
  counts?: { total: number; failed: number; matching: number };
  cursor?: string;
}

interface HistoryResult extends Omit<Page, "cursor"> {
  loading: boolean;
  fetching: boolean;
  error?: string;
  retry(): void;
  more?(): void;
}

const EMPTY: HistoryResult = { traces: [], lines: [], loading: false, fetching: false, retry() {} };
const REFRESH_MS = 2_000;
const Context = createContext<{ ref: ApplicationRef; active: boolean; live: boolean } | undefined>(undefined);
export const HistoryProvider = Context.Provider;

/** A Docker line can also be in the daemon's retained history. Keep the live
 * copy (it knows the previous run) and the multiplicity of genuine repeats. */
export function mergeLogs(live: readonly LogLine[], stored: readonly LogLine[]): readonly LogLine[] {
  if (!stored.length) return live;
  if (!live.length) return stored;
  const liveCopy = logMatches(live, false);
  const add = stored.filter((l) => !liveCopy(l));
  return add.length ? recent([...live, ...add]) : live;
}

const isRecent = (t: Trace) => Date.now() - (t.time + t.duration) < 10_000;
const sameTrace = (a: Trace, b: Trace) => a.id === b.id && a.time === b.time && a.duration === b.duration && a.error === b.error && a.name === b.name;

// Only a continuation can expire. A rejected first request is an error in
// the query itself, and a transport failure can retry the same page.
function expiredPage(error: unknown) {
  if (error instanceof BridgeError && error.code === "InvalidArgument") return undefined;
  throw error;
}

function samePreview(full: Trace, preview: Trace) {
  // A real parent can supersede a network observation without changing
  // the trace duration or name. The daemon also updates the parent's peer.
  return !full.moreSpans && sameTrace(full, preview) && preview.spans.every((s, i) => {
    const old = full.spans[i];
    return old?.id === s.id && old.parent === s.parent && old.peer === s.peer && old.caller === s.caller;
  });
}

/** A trace list cursor addresses the next trace. Only a query for a specific
 * trace has a span cursor. Never draw a partial waterfall as a complete one. */
export async function readPage(ref: ApplicationRef, query: HistoryQuery, signal: AbortSignal, cursor?: string, previous?: readonly Trace[]): Promise<Page> {
  const logs = query.kind === "logs";
  const request = {
    fleet: ref.fleet, instance: ref.instance, ...query, kind: logs ? "logs" : "traces", nodes: query.nodes ? [...query.nodes] : undefined,
    since: query.since?.toString(), until: query.until?.toString(), limit: query.limit ?? (logs ? 500 : 100),
  };
  const lines: LogLine[] = [], visited = new Set<string>();
  let trace: Trace | undefined;
  let restarts = 0;
  function restart() {
    if (++restarts > 2) throw new Error("This trace is still changing. Try again in a moment.");
    trace = undefined;
    cursor = undefined;
    visited.clear();
    lines.length = 0;
  }
  for (;;) {
    // A later SDK batch can invalidate a continuation within a trace.
    const reply = await rpc("QueryApplicationTelemetry", { ...request, cursor }, { timeoutMs: 15_000, signal, target: ref.target })
      .catch(visited.size ? expiredPage : undefined);
    signal.throwIfAborted();
    if (!reply) { restart(); continue; }
    const next = reply.nextCursor || undefined;
    if (logs) {
      lines.push(...logLines(reply));
      // A single trace's output can run to several pages. Normal console
      // views already have a live tail and need just the latest SDK records.
      if (!query.traceId || !next || lines.length >= MAX_LINES) return { lines: recent(lines.reverse()), traces: [] };
    } else {
      const traces = tracesOf(reply);
      if (query.kind === "calls" && traces.some((t) => t.moreSpans)) {
        // The call being inspected can be the last step in a large trace.
        // Reuse a finished trace on refresh, but allow for late SDK batches.
        const full: Trace[] = [];
        for (const t of traces) {
          if (!t.moreSpans) { full.push(t); continue; }
          const known = previous?.find((p) => samePreview(p, t));
          if (known && !isRecent(t)) full.push(known);
          else full.push(...(await readPage(ref, { traceId: t.id }, signal)).traces);
        }
        return { traces: full, lines, cursor: next };
      }
      if (!query.traceId) {
        const { totalTraces: total, failedTraces: failed, matchingTraces: matching } = reply;
        const counts = total !== undefined && failed !== undefined && matching !== undefined
          ? { total, failed, matching } : undefined;
        return { traces, lines, cursor: next, counts };
      }
      const part = traces[0];
      if (!part) return { traces: [], lines };
      if (trace) {
        // A late root can sort before the cursor. Adjusting the offsets
        // alone would leave it out of the waterfall altogether.
        if (!sameTrace(trace, part)) {
          restart();
          continue;
        }
        trace.spans.push(...part.spans);
        trace = { ...part, spans: trace.spans };
      } else trace = part;
      if (!next && !part.moreSpans) return { traces: [trace], lines };
    }
    if (!next || visited.has(next)) throw new Error("Fleet could not read the rest of this trace.");
    visited.add(next);
    cursor = next;
  }
}

// Refresh the latest page while the user reads. Keep the reader's cursor
// only while the pages still overlap and agree with the retained totals.
export class History {
  private value: HistoryResult = EMPTY;
  private listeners = new Set<() => void>();
  private timer?: ReturnType<typeof setTimeout>;
  private request?: AbortController;
  private cursor?: string;
  private older?: readonly Trace[];
  private lookups = 0;
  private active = false;
  private live = true;
  private covered = false;

  constructor(private readonly ref: ApplicationRef, private readonly query: HistoryQuery) {}

  get = () => this.value;
  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };
  private update(value: Partial<HistoryResult>) {
    this.value = { ...this.value, ...value };
    for (const listener of this.listeners) listener();
  }

  start = (live = true, covered = false) => {
    const returning = this.covered && live === this.live && this.value !== EMPTY && !this.value.fetching && !this.value.error;
    this.covered = covered;
    if (covered) return idle();
    this.active = true;
    this.live = live;
    this.lookups = 0;
    if (returning) {
      // Give the virtual list time to restore the opener and hold its rows
      // under the keyboard. The next quiet refresh can offer new arrivals.
      if (live) this.timer = setTimeout(this.retry, REFRESH_MS);
    } else {
      // A fresh map can arrive well before the first page after a reconnect.
      // Keep the reader's place, but don't claim a prior answer is current.
      this.update({ loading: true, fetching: true, error: undefined });
      if (this.query.text) this.timer = setTimeout(this.retry, 180);
      else this.retry();
    }
    return () => {
      this.active = false;
      clearTimeout(this.timer);
      this.request?.abort();
      this.request = undefined;
    };
  };

  private retry = () => void this.load();
  private more = () => {
    if (!this.cursor || this.value.fetching) return;
    // A quiet refresh can be in flight while Load more is still enabled.
    // Follow the cursor the reader saw, then resume refreshing the head.
    this.request?.abort();
    this.request = undefined;
    void this.load(this.cursor);
  };

  private async load(cursor?: string) {
    if (!this.active || this.request) return;
    clearTimeout(this.timer);
    const controller = this.request = new AbortController();
    const { signal } = controller;
    if (cursor || this.value.error) {
      const loading = !cursor && !this.value.traces.length && !this.value.lines.length;
      this.update({ loading, fetching: true, error: undefined });
    }
    try {
      let page = await readPage(this.ref, this.query, signal, cursor, this.value.traces).catch(cursor ? expiredPage : undefined);
      if (signal.aborted) return;
      if (!page || (cursor && page.counts && page.counts.matching < this.value.traces.length + page.traces.length)) {
        // The daemon rejected an expired cursor or eviction overtook Load
        // more. Retry from the head without attaching the old tail.
        cursor = undefined;
        this.cursor = undefined;
        this.older = undefined;
        if (!page || page.counts?.matching) page = await readPage(this.ref, this.query, signal);
      }
      if (signal.aborted) return;
      const single = this.query.traceId && this.query.kind !== "logs";
      let traces = page.traces;
      if (cursor) {
        const known = new Set(this.value.traces.map((t) => t.id));
        traces = [...this.value.traces, ...traces.filter((t) => !known.has(t.id))];
        this.older = traces;
      } else if (this.older) {
        // Never stitch across a gap or append an expired tail to a
        // complete result. A fresh cursor can reach the missing page.
        const last = traces.at(-1)?.id;
        const overlap = this.older.findIndex((t) => t.id === last);
        const ids = new Set(traces.map((t) => t.id));
        const tail = this.older.slice(overlap + 1).filter((t) => !ids.has(t.id));
        const size = traces.length + tail.length;
        const remaining = page.counts && page.counts.matching - size;
        if (page.cursor && overlap >= 0 && (remaining === undefined || remaining === 0 || (this.cursor && remaining > 0))) {
          traces = [...traces, ...tail];
          if (remaining === 0) this.cursor = undefined;
        } else this.older = undefined;
      }
      if (!this.older || cursor) this.cursor = page.cursor;
      // Each service exports its own batch. A console line, or a child
      // span, may arrive several seconds before the root and its siblings.
      // Give a fresh trace time to fill in, then leave the waterfall still.
      const trace = traces[0];
      const recent = !trace || isRecent(trace);
      const again = this.live && (!single || (recent && ++this.lookups < 4));
      this.update({ traces, counts: page.counts, lines: reuseLines(this.value.lines, page.lines), loading: !!single && !trace && again,
        fetching: false, retry: this.retry, more: this.cursor ? this.more : undefined });
      if (again && !signal.aborted) this.timer = setTimeout(this.retry, REFRESH_MS);
    } catch (error) {
      if (!signal.aborted) this.update({ error: applicationError(error, "Application telemetry"), loading: false, fetching: false,
        retry: cursor ? this.more : this.retry, more: this.cursor ? this.more : undefined });
    } finally {
      if (this.request === controller) this.request = undefined;
    }
  }
}

const idle = () => () => {};
const empty = () => EMPTY;
const FIRST = { ...EMPTY, loading: true };

export function useHistory(query?: HistoryQuery, covered = false): HistoryResult {
  const ctx = useContext(Context);
  const key = query && JSON.stringify(query);
  const ref = ctx?.ref;
  const history = useMemo(() => ref && key ? new History(ref, JSON.parse(key)) : undefined, [ref, key]);
  useEffect(() => ctx?.active && history ? history.start(ctx.live, covered) : undefined, [history, ctx?.active, ctx?.live, covered]);
  const result = useSyncExternalStore(history?.subscribe ?? idle, history?.get ?? empty, empty);
  return history && ctx?.active && result === EMPTY ? FIRST : result;
}
