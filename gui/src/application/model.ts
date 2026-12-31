// The renderer model shared by the map, the list and the detail views.
export type Status = "running" | "starting" | "unhealthy" | "failing" | "stopped" | "completed" | "absent" | "unknown";

/** What a thing is. It decides the shape on the map; the product decides the glyph; colour carries state only. */
export type Kind =
  | "service" | "worker" | "job" | "web" | "proxy" | "database" | "cache" | "queue" | "search" | "storage"
  | "observability" | "collector" | "identity" | "mail" | "admin" | "unknown"
  | "process"    // runs in the instance itself, not in a container (npm run dev)
  | "external";  // outside the instance, known only because something calls it

export interface AppNode {
  id: string;
  name: string;
  /** Undefined for external nodes: they stand outside every group. */
  group?: string;
  kind: Kind;
  /** Product id, such as "postgresql"; undefined for the user's own code. */
  product?: string;
  /** Language of the user's own code: "node", "python", "go", "java", "dotnet". */
  runtime?: string;
  status: Status;
  /** Why it is in this status, in words: "health check failing: GET /healthz returned 503". */
  reason?: string;
  /** The reason in at most three words, for the map: "Out of memory". Without it the panel makes one from `reason`. */
  cause?: string;
  /** What its program ended with. Other than 0, it did not stop as it should. */
  exitCode?: number;
  image?: string;
  ports?: number[];
  /** Those of its ports that answer at localhost in the instance. Undefined while nobody looked. */
  published?: number[];
  /** Internal TCP ports Fleet can forward on request. */
  forwardable?: readonly number[];
  replicas?: { ready: number; want: number };
  restarts?: number;
  cpu?: number;       // percent of one core
  memory?: number;    // bytes
  since?: number;     // ms, when it entered this status
  /** Actions available on this node, as reported by the daemon. */
  actions?: readonly string[];
  /** Version of the target the user saw when choosing an action. */
  actionToken?: string;
  /** The daemon has a saved type for this service or workload. */
  corrected?: boolean;
  /** Absent on a native process, which opens an instance shell. */
  shell?: ShellTarget;
  /** Telemetry was received from it in the last minutes. */
  telemetry?: boolean;
}

export type ShellTarget =
  | { dockerId: string; dockerSocket?: string }
  | { podmanId: string }
  | { context: string; namespace: string; pod: string; container: string };

export interface AppGroup {
  id: string;
  name: string;
  kind: "compose" | "kubernetes" | "containers" | "instance";
  where?: string;
  canForget?: boolean;
}

/** `traces` edges have numbers. `sockets` edges only prove a connection: no rate may be shown or animated for them.
 *  `declared` edges come from depends_on and were never seen in use. */
export type EdgeSource = "traces" | "sockets" | "declared";
export interface AppEdge {
  id: string; from: string; to: string; source: EdgeSource;
  rps?: number; errors?: number /* share, 0..1 */; p50?: number; p95?: number; // ms
  /** It only carries telemetry to a collector: hidden on the map by default. */
  plumbing?: boolean;
}

export interface App { groups: AppGroup[]; nodes: AppNode[]; edges: AppEdge[] }

/** A forward is starting until the daemon supplies the loopback port. */
export interface ForwardedPort { node: string; port: number; instancePort?: number }

export interface LogLine {
  time: number;
  node: string;
  level: "debug" | "info" | "warn" | "error";
  text: string;
  /** From an earlier run of this container. */
  previous?: boolean;
  traceId?: string;
  /** How many characters were cut off at its end. */
  cut?: number;
}
export interface Span {
  id: string; parent?: string; node: string; name: string; kind: "server" | "client" | "producer" | "consumer" | "internal";
  start: number /* ms after the trace began */; duration: number; error?: string; attributes: Record<string, string>;
  /** The node this client or producer span called, when fleet could tell. A database or a queue sends no spans of its own. */
  peer?: string;
  /** Verified caller of a server or consumer step with no observed parent. */
  caller?: string;
}
export interface Trace {
  id: string;
  name: string;
  time: number;
  duration: number;
  error: boolean;
  spans: Span[];
  /** A list page did not fit the whole trace. Fetch by id before opening it. */
  moreSpans?: boolean;
}

export type Selection = { type: "node"; id: string } | { type: "edge"; id: string } | { type: "trace"; id: string } | undefined;

export interface Cluster {
  name: string;
  state: "on" | "off" | "remote";
  context: string;
  detail?: string;
  /** A local cluster that the instance user can start. */
  canStart?: boolean;
  starting?: boolean;
  actionToken?: string;
}
export interface ComposeFile { path: string; services: string[]; canStart?: boolean; canOpen?: boolean }

/** Sources and limitations of the current discovery. */
export interface Sources {
  engine: "own" | "shared" | "denied" | "none";
  clusters?: Cluster[];
  files?: ComposeFile[];
  detail?: string;
  user?: string;
  socket?: string;
  otherContainers?: number;
  finishedContainers?: number;
  /** Fleet collects from the first time the panel is opened. "off": the user turned it off for this instance.
   *  "nothing-listening": the apps send it where nobody hears it, and fleet cannot stand in there. */
  telemetry?: "receiving" | "nothing-listening" | "encrypted" | "none-seen" | "off";
  /** Where fleet itself takes the telemetry in, because nothing else listens there: "otel-collector:4317". */
  standIn?: string;
  /** The verified destination where neither the collector nor Fleet can listen. */
  unservedTarget?: string;
  /** Older daemons don't distinguish a first listen from later silence. */
  waiting?: boolean;
  hasTraces?: boolean;
  sampled?: boolean;
  missed?: boolean;
  telemetryDetail?: string;
  helper: "ready" | "starting" | "failed";
}
