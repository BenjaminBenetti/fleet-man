// Log lines and traces for the sample applications that have none of their own.
import type { App, AppNode, Kind, LogLine, Span, Trace } from "../../src/application/model";
import { stateOf } from "../../src/application/shared/words";

const PATHS = ["/items", "/items/42", "/healthz", "/search?q=mug", "/cart", "/users/7", "/orders"];
type Say = (i: number) => [LogLine["level"], string];
const request: Say = (i) => (i % 17 === 11 ? ["warn", `GET ${PATHS[i % 7]} 200 ${900 + (i % 9) * 40}ms slow`] : ["info", `GET ${PATHS[i % 7]} 200 ${6 + (i % 23)}ms`]);
const SAY: Partial<Record<Kind, Say>> = {
  worker: (i) => ["info", `handled message ${41000 + i} in ${12 + (i % 31)} ms`],
  database: (i) => ["info", `LOG:  checkpoint complete: wrote ${40 + (i % 60)} buffers (0.2%)`],
  cache: (i) => ["info", `1:M * ${i % 2 ? "Background saving terminated with success" : "100 changes in 300 seconds. Saving..."}`],
  queue: (i) => ["info", `accepted connection ${800 + i} from 172.22.0.${9 + (i % 20)}`],
  storage: (i) => ["info", `scanned ${120 + (i % 40)} objects`],
  search: (i) => ["info", `[gc][${400 + i}] overhead, spent [${200 + (i % 90)}ms] collecting in the last [1s]`],
  collector: (i) => ["info", `Traces {"resource spans": ${2 + (i % 4)}, "spans": ${61 + ((i * 17) % 90)}}`],
};
/** Line number `i` of a node. */
export function said(n: AppNode, i: number, time: number): LogLine {
  const [level, text] = stateOf(n) === "failing" ? (["error", i % 2 ? "fatal: could not read the configuration: DATABASE_URL is not set" : "exiting with code 1"] as const) : (SAY[n.kind] ?? request)(i);
  return { time, node: n.id, level, text };
}

const SPEAKS = new Set(["running", "unhealthy", "failing", "starting"]);
export const speaks = (n: AppNode): boolean => n.kind !== "external" && SPEAKS.has(stateOf(n));

/** What was said in the minutes before. */
export function past(app: App, now: number, lines = 240): LogLine[] {
  const who = app.nodes.filter(speaks);
  return who.length ? Array.from({ length: lines }, (_, i) => said(who[(i * 7) % who.length]!, i, now - (lines - i) * 3700)) : [];
}

const hex = (a: number, length: number) => {
  let x = (Math.imul(a + 7, 2654435761) + 12345) >>> 0, out = "";
  while (out.length < length) out += (x = (Math.imul(x ^ (x >>> 15), 2246822519) + 3266489917) >>> 0).toString(16).padStart(8, "0");
  return out.slice(0, length);
};

/** Request number `i`: into the application where nothing calls, one step on, and to all that this one uses. */
export function requested(app: App, i: number, time: number): Trace | undefined {
  const calls = app.edges.filter((e) => e.source === "traces" && !e.plumbing), called = new Set(calls.map((e) => e.to));
  const first = calls.filter((e) => !called.has(e.from)), into = first[(i * 5) % (first.length || 1)];
  if (!into) return undefined;
  const failed = i % 9 < (into.errors ?? 0) * 9, uses = calls.filter((e) => e.from === into.to), name = (id: string) => app.nodes.find((n) => n.id === id)?.name ?? id, path = PATHS[(i * 3) % 7]!.replace(/\?.*/, "").replace(/\d+/, ":id");
  let at = 3;
  const last = uses.map((e, k): Span => {
    const duration = (e.p50 ?? 2) + ((i + k) % 5) * 0.7, start = at;
    at += duration + 0.6;
    return { id: `${hex(i, 8)}${k + 3}`, parent: `${hex(i, 8)}2`, node: into.to, name: `${name(e.to)} call`, kind: "client", start, duration, peer: e.to, attributes: { "server.address": name(e.to) } };
  });
  const error = failed ? "timeout after 1000 ms" : undefined, end = failed ? 1000 : at + 2, status = failed ? "504" : "200";
  const spans: Span[] = [
    { id: `${hex(i, 8)}0`, node: into.from, name: `GET ${path}`, kind: "server", start: 0, duration: end + 3, attributes: { "http.request.method": "GET", "http.route": path, "http.response.status_code": status }, ...(error && { error: "upstream returned 504" }) },
    { id: `${hex(i, 8)}2`, parent: `${hex(i, 8)}0`, node: into.to, name: `GET ${path}`, kind: "server", start: 1.2, duration: end, attributes: { "http.request.method": "GET", "http.route": path, "http.response.status_code": status }, ...(error && { error }) },
    ...last,
  ];
  return { id: hex(i + 5000, 32), name: spans[0]!.name, time, duration: end + 3, error: failed, spans };
}
