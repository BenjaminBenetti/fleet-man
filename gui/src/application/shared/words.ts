// What the panel says, in one place: the states, what things are, counts and
// numbers. The map, the list, the details and screen readers all use these.
import type { Tone } from "../../lib/instance";
import type { App, AppNode, EdgeSource, Kind, Sources, Status } from "../model";
import { nameOf } from "./products";

// ---- states ------------------------------------------------------------------------

/** A status this build does not know is shown as such, never guessed. */
export type State = Status;
export const STATE: Record<State, { word: string; tone: Tone }> = {
  running: { word: "Running", tone: "success" }, starting: { word: "Starting", tone: "info" }, unhealthy: { word: "Unhealthy", tone: "warning" }, failing: { word: "Failing", tone: "danger" },
  stopped: { word: "Stopped", tone: "neutral" }, completed: { word: "Finished", tone: "neutral" }, absent: { word: "Not created", tone: "neutral" }, unknown: { word: "State unknown", tone: "neutral" },
};
export const stateOf = (n: AppNode): State => (Object.hasOwn(STATE, n.status) ? n.status : "unknown");
/** Whether it does its work. */
export const isUp = (s: State): boolean => s === "running";
/** Whether its program runs at all, well or not. */
export const isOff = (s: State): boolean => s === "stopped" || s === "completed" || s === "absent";

/** An empty history does not mean Fleet can hear the next request. */
export function captureLimit(s?: Sources): string | undefined {
  if (s?.telemetry !== "none-seen" || s.standIn || s.engine === "own") return;
  return s.telemetryDetail || (s.engine === "shared"
    ? "Fleet cannot isolate telemetry on this shared engine."
    : "Telemetry needs access to a container engine in the instance.");
}

/** What wants a look, the worst first. One that is stopped wants one only when
 * something still calls it, or when it ended with an error. */
export type Trouble = "failing" | "unhealthy" | "called" | "ended";
const WORST: Record<Trouble, number> = { failing: 0, unhealthy: 1, called: 2, ended: 3 };
export function troubleOf(n: AppNode, called = false): Trouble | undefined {
  const s = stateOf(n);
  if (n.kind === "external") return undefined;
  if (s === "failing" || s === "unhealthy") return s;
  if (!isOff(s)) return undefined;
  return called && s !== "completed" ? "called" : s === "stopped" && n.exitCode ? "ended" : undefined;
}
/** The nodes that want a look, by id, in the order in which to look at them. */
export function troubles(app: App): Map<string, Trouble> {
  const called = new Set(app.edges.filter((e) => !e.plumbing && e.from !== e.to && e.source === "traces" && (e.rps ?? 0) > 0).map((e) => e.to));
  return new Map(app.nodes.flatMap((n) => { const t = troubleOf(n, called.has(n.id)); return t ? [[n.id, t] as const] : []; }).sort((a, b) => WORST[a[1]] - WORST[b[1]]));
}

/** What a collapsed group is marked with: its worst part, and "partly" when all
 * that is wrong is that some of it does not run. */
export type Sign = State | "partly";
const BAD: State[] = ["failing", "unhealthy", "unknown", "starting"];
export function worst(states: readonly State[]): Sign {
  for (const s of BAD) if (states.includes(s)) return s;
  if (!states.includes("running")) return states[0] ?? "unknown";
  return states.some((s) => s === "stopped" || s === "absent") ? "partly" : "running";
}

/** From this share of failed calls on, a line is drawn as failing. */
const MANY = 0.01;
export const isFailing = (l: { errors?: number; source: EdgeSource }): boolean => l.source === "traces" && (l.errors ?? 0) >= MANY;

/** What is wrong first, what runs last. */
const ORDER: State[] = ["failing", "unhealthy", "unknown", "starting", "stopped", "absent", "completed", "running"];
export interface Count { state: State; nodes: AppNode[] }
/** How many are in which state: together they are all of the containers. */
export function tally(nodes: readonly AppNode[]): Count[] {
  const own = nodes.filter((n) => n.kind !== "external");
  return ORDER.map((state) => ({ state, nodes: own.filter((n) => stateOf(n) === state) })).filter((c) => c.nodes.length);
}
const said = (c: Count) => `${c.nodes.length} ${STATE[c.state].word.toLowerCase()}`;
/** "1 unhealthy, 1 stopped, 7 running" */
export const countOf = (nodes: readonly AppNode[]): string => tally(nodes).map(said).join(", ");
/** The same with names: "1 unhealthy: api". */
export const breakdown = (nodes: readonly AppNode[]): string[] => tally(nodes).map((c) => `${said(c)}${c.state === "running" ? "" : `: ${short(c.nodes.map((n) => n.name))}`}`);
/** In few words, for a group: "1 failing of 3", or "3 of 4 running". */
export function gist(nodes: readonly AppNode[]): string {
  const all = tally(nodes), many = all.reduce((n, c) => n + c.nodes.length, 0), up = all.find((c) => c.state === "running")?.nodes.length ?? 0, bad = all.filter((c) => c.state === "failing" || c.state === "unhealthy").map(said);
  if (bad.length) return `${bad.join(", ")} of ${many}`;
  return up === many ? `${many} running` : `${up} of ${many} running`;
}

// ---- what a thing is -----------------------------------------------------------------

export const KIND: Record<Kind, string> = {
  service: "service", worker: "worker", job: "job", web: "web app", proxy: "proxy", database: "database", cache: "cache", queue: "message queue", search: "search engine", storage: "object storage",
  observability: "monitoring", collector: "collector", identity: "sign-in service", mail: "mail server", admin: "admin tool", unknown: "container", process: "process", external: "outside service",
};
const kindOf = (kind: string): string => (Object.hasOwn(KIND, kind) ? KIND[kind as Kind] : KIND.unknown);
export const sentence = (text: string): string => text.charAt(0).toUpperCase() + text.slice(1);

/** An image without its registry and tag. */
export const imageName = (image: string): string => image.replace(/@.*$/, "").split("/").pop()!.replace(/:.*$/, "");
const versionOf = (image: string | undefined): string | undefined => /:v?(\d{1,3}(?:\.\d+)?)(?!\d)[^/]*$/.exec((image ?? "").replace(/@.*$/, ""))?.[1];

/** What it is made of: "PostgreSQL 16", "Node.js". */
function makerOf(n: AppNode): string {
  if (!n.product) return n.runtime ? nameOf(n.runtime) : "";
  const product = n.product === "otel-collector" ? "opentelemetry" : n.product;
  // A custom image, or a type the user corrected, can have a tag that
  // describes something else entirely (e.g. node:22 is not Redis 22).
  const repo = imageName(n.image ?? "").toLowerCase();
  const matches = repo === product || (product === "postgresql" && repo === "postgres")
    || (product === "mongodb" && repo === "mongo") || (product === "opentelemetry" && repo.startsWith("opentelemetry-collector"));
  return [nameOf(product), matches ? versionOf(n.image) : undefined].filter(Boolean).join(" ");
}

/** What a thing is, in few words: its product or language, or else its image. */
export const whatOf = (n: AppNode): string => makerOf(n) || (n.image ? imageName(n.image) : sentence(kindOf(n.kind)));

/** A store outside is a store all the same. */
const STORES: Record<string, Kind> = { postgresql: "database", mysql: "database", mariadb: "database", mongodb: "database", redis: "cache", valkey: "cache", rabbitmq: "queue", kafka: "queue", opensearch: "search", elasticsearch: "search", minio: "storage" };
/** What a thing is, in full: "PostgreSQL 16 database", "Go service". */
export function whatIs(n: AppNode): string {
  const maker = makerOf(n), kind = n.kind === "external" ? kindOf(STORES[n.product ?? ""] ?? "external") : kindOf(n.kind);
  if (!maker) return n.kind === "unknown" ? "Not recognised" : sentence(kind);
  return `${maker} ${kind}`;
}

/** Why it is in trouble, in at most three words. */
export function causeOf(n: AppNode, trouble?: Trouble): string {
  const s = stateOf(n), r = n.reason ?? "";
  if (trouble === "called") return `${STATE[s].word}, still called`;
  if (n.cause) return n.cause;
  if (trouble === "ended") return `Exit code ${n.exitCode}`;
  for (const [is, words] of CAUSES) { const m = is.exec(r); if (m) return words.replace("$1", m[1] ?? ""); }
  return r && r.length <= 24 && r.split(/\s+/).length <= 3 ? sentence(r) : STATE[s].word;
}
const CAUSES: [RegExp, string][] = [
  [/^starting again, (try \d+)/i, "Restarting, $1"], [/^starting again/i, "Starting again"],
  [/out of memory|\boom ?kill|killed for using more/i, "Out of memory"],
  [/health ?check.*?\b([1-5]\d\d)\b/i, "Health check $1"], [/probe.*?\b(?:returned|code:?|status) ?([1-5]\d\d)\b/i, "Probe answered $1"],
  [/probe.*?(?:time ?out|timed out|deadline)/i, "Probe timed out"], [/health ?check.*?(?:time ?out|timed out|deadline)/i, "Health check timeout"],
  [/image.*?(?:pull|not found)|pull.*?image|manifest unknown/i, "Image not found"],
  [/exit(?:ed)?(?: with)?(?: exit)? code (\d+)/i, "Exit code $1"], [/probe/i, "Probe failing"], [/health ?check/i, "Health check failing"], [/crash ?loop/i, "Crash loop"],
];

/** Prefer the address the user can open in the instance. */
export const primaryPort = (n: AppNode) => n.published?.[0] ?? n.ports?.[0];

/** The line under a name on the map. `port` stays when there is no room for all of it. */
export function noteOf(n: AppNode, trouble?: Trouble): { text: string; port?: string; /** The whole sentence, for a closer look. */ full?: string } {
  const s = stateOf(n), full = n.reason && sentence(n.reason);
  if (n.kind === "external") return { text: n.product ? `${nameOf(n.product)}, outside` : "Outside this instance", full };
  if (trouble === "called") {
    const text = causeOf(n, trouble);
    return { text, full: full ? `${text}. ${full}` : text };
  }
  if (trouble) return { text: causeOf(n, trouble), full };
  if (s === "starting") return { text: n.replicas ? `${n.replicas.ready} of ${n.replicas.want} ready` : STATE[s].word, full };
  if (s !== "running") return { text: STATE[s].word, full };
  const p = primaryPort(n), port = p ? `:${p}` : undefined;
  return { text: n.replicas && n.replicas.want > 1 ? `${whatOf(n)} · ${n.replicas.ready}/${n.replicas.want}` : [whatOf(n), port].filter(Boolean).join(" · "), port };
}

/** All of it for a screen reader. */
export function describe(n: AppNode, app: App): string {
  const name = (id: string) => app.nodes.find((x) => x.id === id)?.name ?? id, group = app.groups.find((g) => g.id === n.group)?.name, s = stateOf(n);
  const others = (at: "from" | "to", other: "from" | "to") => [...new Set(app.edges.filter((e) => e[at] === n.id && !e.plumbing && e.source === "traces").map((e) => name(e[other])))];
  const calls = others("from", "to"), by = others("to", "from");
  const connected = app.edges.filter((e) => e.source === "sockets" && !e.plumbing && (e.from === n.id || e.to === n.id))
    .map((e) => name(e.from === n.id ? e.to : e.from));
  const depends = app.edges.filter((e) => e.source === "declared" && e.from === n.id).map((e) => name(e.to));
  return [
    `${n.name}, ${whatIs(n)}${n.kind === "external" ? ", outside this instance" : group ? ` in ${group}` : ""}`,
    n.kind === "external" ? "" : STATE[s].word + (n.reason && s !== "running" ? `: ${n.reason}` : ""),
    depends.length ? `Depends on ${short(depends)}` : "",
    calls.length ? `Calls ${short(calls)}` : "", by.length ? `Called by ${short(by)}` : "",
    connected.length ? `Connection seen with ${short(connected)}, call rate unknown` : "", n.telemetry ? "Sends telemetry" : "",
  ].filter(Boolean).join(". ");
}

/** Whether a connection can still be open. A line to or from something that does not run is of the past. */
export function isPast(e: { from: string; to: string; source: EdgeSource }, nodes: ReadonlyMap<string, AppNode>): boolean {
  const off = (id: string) => { const n = nodes.get(id); return !!n && n.kind !== "external" && isOff(stateOf(n)); };
  return e.source === "sockets" && (off(e.from) || off(e.to));
}

const NO_PAGE: ReadonlySet<number> = new Set([5432, 5433, 3306, 27017, 6379, 5672, 9092, 4222, 1025, 4317, 4318]);
/** Whether a port is likely to answer a browser. */
export const hasPage = (n: AppNode, port: number): boolean => n.kind !== "database" && n.kind !== "cache" && n.kind !== "collector" && !NO_PAGE.has(port);

// ---- numbers ---------------------------------------------------------------------------

export function ms(value: number): string {
  if (value < 0.095) return "< 0.1 ms";
  if (value < 9.95) return `${value.toFixed(1)} ms`;
  if (value < 999.5) return `${Math.round(value)} ms`;
  if (value < 9_995) return `${(value / 1000).toFixed(2)} s`;
  if (value < 59_950) return `${(value / 1000).toFixed(1)} s`;
  const s = Math.round(value / 1000);
  return `${Math.floor(s / 60)} min ${s % 60} s`;
}

/** A time on an axis, without digits it does not need. */
export const tick = (value: number): string => (value === 0 ? "0" : value < 1000 ? `${Number(value.toPrecision(3))} ms` : `${Number((value / 1000).toPrecision(3))} s`);

export function rate(rps: number): string {
  if (rps === 0) return "0/s";
  if (rps < 0.095) return `${Math.max(1, Math.round(rps * 60))}/min`;
  return rps < 9.95 ? `${rps.toFixed(1)}/s` : `${Math.round(rps)}/s`;
}

export function share(x: number): string {
  if (x <= 0) return "0%";
  if (x < 0.001) return "< 0.1%";
  return x < 0.0995 ? `${Number((x * 100).toFixed(1))}%` : `${Math.round(x * 100)}%`;
}

/** How long something has been so: "6 min", "3 h". */
export function lasting(from: number, now: number): string {
  const s = Math.max(0, Math.round((now - from) / 1000));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 48 * 3600) return `${Math.floor(s / 3600)} h`;
  return `${Math.floor(s / 86400)} days`;
}

const two = (n: number, digits = 2) => String(n).padStart(digits, "0");
export function clock(time: number, fine = false): string {
  const d = new Date(time);
  return `${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}${fine ? `.${two(d.getMilliseconds(), 3)}` : ""}`;
}

export const count = (n: number, one: string, many = `${one}s`): string => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;

/** "a, b and c" */
export const list = (names: readonly string[]): string => (names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`);
/** The same, cut to the first few. */
export const short = (names: readonly string[], most = 4): string => (names.length > most ? `${names.slice(0, most).join(", ")} and ${names.length - most} more` : list(names));
