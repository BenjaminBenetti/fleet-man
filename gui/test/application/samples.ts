// Made-up applications for judging density and the odd cases.
import type { App, AppEdge, AppNode, EdgeSource, Kind, Status } from "../../src/application/model";
import { FOOT } from "../../src/application/map/shapes";

type More = Partial<Omit<AppNode, "id" | "name" | "group" | "kind" | "status">>;
const n = (group: string, name: string, kind: Kind, status: Status = "running", more: More = {}): AppNode => ({ id: `${group}/${name}`, name, group, kind, status, ...more });
const e = (from: string, to: string, source: EdgeSource = "sockets", more: Partial<AppEdge> = {}): AppEdge => ({ id: `${from}>${to}`, from, to, source, ...more });
const compose = (id: string) => ({ id, name: id, kind: "compose" as const });
const PG = { product: "postgresql", image: "postgres:17-alpine", ports: [5432] }, RD = { product: "redis", image: "redis:8", ports: [6379] }, NODE = { runtime: "node" }, GO = { runtime: "go" };

/** Sixty services of one namespace: what a monorepo's dev cluster looks like. */
export function flat60(): App {
  const areas = ["account", "billing", "catalog", "checkout", "delivery", "invoice", "loyalty", "media", "notify", "order", "payment", "pricing", "review", "stock", "tax"];
  const nodes: AppNode[] = [n("shop", "ingress", "proxy", "running", { product: "traefik", ports: [443] }), n("shop", "storefront", "web", "running", NODE), n("shop", "backoffice", "web", "running", NODE)], edges: AppEdge[] = [];
  const at = (name: string) => `shop/${name}`;
  edges.push(e(at("ingress"), at("storefront")), e(at("ingress"), at("backoffice")));
  areas.forEach((a, i) => {
    const s: Status = i === 4 ? "unhealthy" : i === 9 ? "failing" : i === 12 ? "stopped" : "running";
    nodes.push(n("shop", `${a}-api`, "service", s, { ...(i % 3 ? NODE : GO), ports: [3000 + i], replicas: { ready: s === "failing" ? 0 : 2, want: 2 }, reason: s === "failing" ? "crash loop: exit code 1, 8 restarts" : s === "unhealthy" ? "readiness probe failing: timeout after 1 s" : undefined }));
    nodes.push(n("shop", `${a}-worker`, "worker", i === 7 ? "starting" : "running", i % 2 ? { runtime: "python" } : NODE));
    nodes.push(n("shop", `${a}-db`, "database", "running", i % 4 ? PG : { product: "mongodb", image: "mongo:8", ports: [27017] }));
    edges.push(e(at(i % 2 ? "storefront" : "backoffice"), at(`${a}-api`)), e(at(`${a}-api`), at(`${a}-db`)), e(at(`${a}-worker`), at(`${a}-db`)), e(at(`${a}-worker`), at("rabbitmq")), e(at(`${a}-api`), at("redis")));
    if (i % 3 === 0) edges.push(e(at(`${a}-api`), at(`${areas[(i + 4) % 15]}-api`)));
  });
  nodes.push(n("shop", "redis", "cache", "running", RD), n("shop", "rabbitmq", "queue", "running", { product: "rabbitmq", ports: [5672] }), n("shop", "elasticsearch", "search", "running", { product: "elasticsearch" }));
  for (let i = nodes.length; i < 60; i++) nodes.push(n("shop", `cron-${i - 50}`, "job", "completed", GO));
  return { groups: [{ id: "shop", name: "shop-dev", kind: "kubernetes", where: "minikube" }], nodes, edges };
}

/** Groups of ten, each a small application of its own. */
export function groups(count: number, size = 10): App {
  const app: App = { groups: [], nodes: [], edges: [] };
  const make: [string, Kind, More][] = [["gateway", "proxy", { product: "nginx", ports: [80] }], ["web", "web", NODE], ["api", "service", GO], ["users", "service", { runtime: "java" }], ["mailer", "worker", { runtime: "python" }], ["billing", "service", NODE], ["postgres", "database", PG], ["redis", "cache", RD], ["kafka", "queue", { product: "kafka", ports: [9092] }], ["minio", "storage", { product: "minio", ports: [9000] }]];
  const calls = [[0, 1], [0, 2], [1, 2], [2, 3], [2, 6], [2, 7], [3, 6], [4, 8], [5, 8], [2, 5], [5, 9], [5, 6]];
  const three: [string, Kind, More][] = [["api", "service", NODE], ["worker", "worker", { runtime: "python" }], ["db", "database", PG]];
  const names = ["storefront", "payments", "search", "identity", "reports", "media", "chat", "maps", "ads", "mail", "admin", "ledger", "events", "photos", "tasks", "docs", "wiki", "forms", "polls", "labs"];
  for (let g = 0; g < count; g++) {
    const id = names[g] ?? `project-${g + 1}`, parts = size === 3 ? three : make.slice(0, size);
    app.groups.push(g % 4 === 2 ? { id, name: id, kind: "kubernetes", where: "minikube" } : compose(id));
    parts.forEach(([name, kind, more], k) => {
      const s: Status = (g * 7 + k * 3) % 23 === 5 ? "failing" : (g * 5 + k) % 19 === 6 ? "stopped" : "running";
      app.nodes.push(n(id, name, kind, s, { ...more, reason: s === "failing" ? "crash loop: exit code 1" : undefined }));
    });
    for (const [a, b] of size === 3 ? [[0, 2], [1, 2]] : calls) if (parts[a!] && parts[b!]) app.edges.push(e(`${id}/${parts[a!]![0]}`, `${id}/${parts[b!]![0]}`));
    if (g % 3 === 1) app.edges.push(e(`${app.groups[g - 1]!.id}/api`, `${id}/api`));
  }
  return app;
}

/** Nine services that all use the same three stores, and a collector. */
export function dense(): App {
  const names = ["accounts", "billing", "catalog", "checkout", "emails", "inventory", "orders", "reviews", "shipping"], app: App = { groups: [compose("shop")], nodes: [], edges: [] };
  app.nodes.push(n("shop", "gateway", "proxy", "running", { product: "caddy", ports: [443] }));
  for (const [i, s] of names.entries()) {
    app.nodes.push(n("shop", s, "service", "running", { ...(i % 2 ? NODE : GO), telemetry: true }));
    app.edges.push(e("shop/gateway", `shop/${s}`, "traces", { rps: 3 + i * 4, errors: i === 3 ? 0.12 : 0, p50: 12, p95: 90 }));
    for (const [k, d] of ["postgres", "redis", "kafka"].entries()) app.edges.push(e(`shop/${s}`, `shop/${d}`, "traces", { rps: 4 + ((i * 5 + k * 11) % 30), errors: 0, p50: 2, p95: 9 }));
    app.edges.push(e(`shop/${s}`, "shop/otel-collector", "sockets", { plumbing: true }));
  }
  app.nodes.push(n("shop", "postgres", "database", "running", PG), n("shop", "redis", "cache", "running", RD), n("shop", "kafka", "queue", "running", { product: "kafka", ports: [9092] }), n("shop", "otel-collector", "collector", "running", { product: "opentelemetry", ports: [4317] }));
  return app;
}

/** The usual first look: containers, no telemetry, only open connections. */
export const plain = (edges: "sockets" | "declared" | "none" = "sockets"): App => ({
  groups: [compose("notes")],
  nodes: [n("notes", "web", "web", "running", { ...NODE, ports: [3000] }), n("notes", "api", "service", "running", { runtime: "python", ports: [8000] }), n("notes", "worker", "worker", "running", { runtime: "python" }), n("notes", "db", "database", "running", PG), n("notes", "cache", "cache", "running", RD)],
  edges: edges === "none" ? [] : [e("notes/web", "notes/api", edges), e("notes/api", "notes/db", edges), e("notes/api", "notes/cache", edges), e("notes/worker", "notes/cache", edges), e("notes/worker", "notes/db", "declared")],
});

/** One of every kind, and every state. */
export function every(): App {
  const products: Partial<Record<Kind, More>> = { database: PG, cache: RD, queue: { product: "rabbitmq", ports: [5672] }, proxy: { product: "nginx", ports: [80] }, search: { product: "opensearch" }, storage: { product: "minio" }, observability: { product: "grafana" }, collector: { product: "opentelemetry" }, identity: { product: "keycloak" }, mail: { product: "mailpit" }, admin: { product: "pgadmin" }, service: NODE, worker: { runtime: "python" }, web: NODE, job: GO, process: NODE };
  const kinds = Object.keys(FOOT).filter((k) => k !== "group" && k !== "external") as Kind[];
  const states: Status[] = ["running", "starting", "unhealthy", "failing", "stopped", "completed", "absent"];
  const reason: Partial<Record<Status, string>> = { unhealthy: "health check failing: GET /healthz returned 503", failing: "crash loop: exit code 1, 12 restarts", starting: "1 of 2 pods is ready" };
  return {
    groups: [compose("kinds"), compose("services"), compose("databases")],
    nodes: [...kinds.map((k) => n("kinds", k, k, "running", products[k])), ...states.map((s) => n("services", s, "service", s, { ...NODE, reason: reason[s], replicas: s === "starting" ? { ready: 1, want: 2 } : undefined })), ...states.map((s) => n("databases", `${s}-db`, "database", s, { ...PG, reason: reason[s] })),
      { id: "x1", name: "api.stripe.com", kind: "external", status: "running" }, { id: "x2", name: "customers-db.eu-west-1.rds.amazonaws.com", kind: "external", status: "running", product: "postgresql" }],
    edges: [e("services/running", "x1"), e("services/running", "x2"), e("services/running", "databases/running-db", "traces", { rps: 40, errors: 0 }), e("services/unhealthy", "databases/unhealthy-db", "traces", { rps: 9, errors: 0.2 }), e("services/failing", "databases/failing-db", "declared")],
  };
}

export const long = (): App => ({
  groups: [{ id: "a", name: "edge-and-ingress-for-the-european-storefront-staging", kind: "kubernetes", where: "minikube" }, { id: "b", name: "data", kind: "compose" }],
  nodes: [
    n("a", "edge-gateway-nginx-ingress-controller", "proxy", "running", { product: "nginx", image: "registry.k8s.io/ingress-nginx/controller:v1.12.1", ports: [8080], replicas: { ready: 2, want: 2 } }),
    n("a", "customer-notification-preferences-service", "service", "unhealthy", { ...NODE, image: "europe-docker.pkg.dev/acme-staging/services/customer-notification-preferences:sha-1f2e3d", reason: "readiness probe failing: Get \"http://10.244.1.17:8080/readyz\": context deadline exceeded" }),
    n("a", "recommendation-model-server", "service", "running", { runtime: "python", ports: [8501] }), n("b", "customer-notification-preferences-postgresql", "database", "running", PG),
  ],
  edges: [e("a/edge-gateway-nginx-ingress-controller", "a/customer-notification-preferences-service"), e("a/customer-notification-preferences-service", "b/customer-notification-preferences-postgresql"), e("a/edge-gateway-nginx-ingress-controller", "a/recommendation-model-server")],
});

/** What must not break it: no group, an unknown group, kind and status, an edge to nothing, twice the same id, a circle. */
export const broken = (): App => ({
  groups: [compose("ok"), compose("empty")],
  nodes: [n("ok", "a", "service"), n("ok", "b", "service"), n("ok", "c", "service"), { id: "loose", name: "loose", kind: "service", status: "running" }, n("gone", "lost", "database"), n("ok", "odd", "blockchain" as Kind, "melting" as Status), n("ok", "a", "service"), { id: "", name: "", kind: "unknown", status: "running" }],
  edges: [e("ok/a", "ok/b"), e("ok/b", "ok/c"), e("ok/c", "ok/a"), e("ok/a", "nowhere"), e("ok/a", "ok/a"), e("ok/a", "loose")],
});

export const EMPTY: App = { groups: [], nodes: [], edges: [] };
export const one = (): App => ({ groups: [{ id: "containers", name: "Other containers", kind: "containers" }], nodes: [n("containers", "postgres", "database", "running", PG)], edges: [] });
