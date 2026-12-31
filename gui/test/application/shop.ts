// A made-up shop for the prototype: three compose projects, a Kubernetes
// namespace, a process of the instance itself and a database outside it. All of
// it is worked out from tables: the same data on every load, no random numbers.
import type { App, AppEdge, AppNode, EdgeSource, Kind, LogLine, Sources, Span, Status, Trace } from "../../src/application/model";
import type { Situation } from "../../src/application/panel/situation";

/** The clock of the sample. */
export const NOW = Date.UTC(2026, 11, 31, 10, 42, 30);
const MIN = 60_000, HOUR = 60 * MIN, MB = 1024 * 1024;
const ago = (ms: number) => NOW - ms;

// ---- the application ---------------------------------------------------------------

type Extra = Partial<Omit<AppNode, "id" | "name" | "group" | "kind" | "status">>;
/** The ports that answer at localhost; the rest are reached inside only. */
const PUBLISHED = new Set([8080, 3000, 15672, 4317, 3001, 8081, 9001, 8025, 5173]);
const node = (group: string, name: string, kind: Kind, status: Status, extra: Extra = {}): AppNode => ({ id: `${group}/${name}`, name, group, kind, status, ...(extra.ports && { published: extra.ports.filter((p) => PUBLISHED.has(p)) }), ...extra });

const nodes: AppNode[] = [
  node("storefront", "gateway", "proxy", "running", { product: "nginx", image: "nginx:1.27-otel", ports: [8080], restarts: 0, cpu: 1.4, memory: 14 * MB, since: ago(3 * HOUR), telemetry: true }),
  node("storefront", "web", "web", "running", { runtime: "node", image: "storefront-web", ports: [3000], restarts: 0, cpu: 4.1, memory: 142 * MB, since: ago(3 * HOUR), telemetry: true }),
  node("storefront", "api", "service", "unhealthy", { runtime: "node", image: "storefront-api", ports: [4000], restarts: 1, cpu: 38, memory: 221 * MB, since: ago(6 * MIN), telemetry: true, reason: "health check failing: GET /healthz returned 503" }),
  node("storefront", "orders", "service", "running", { runtime: "node", image: "storefront-orders", ports: [4100], restarts: 0, cpu: 12, memory: 168 * MB, since: ago(3 * HOUR), telemetry: true }),
  node("storefront", "order-worker", "worker", "running", { runtime: "node", image: "storefront-orders", restarts: 0, cpu: 3.2, memory: 131 * MB, since: ago(3 * HOUR), telemetry: true }),
  node("storefront", "email-worker", "worker", "stopped", { runtime: "python", image: "storefront-email", restarts: 0, since: ago(24 * MIN), reason: "exited with code 0" }),
  node("storefront", "migrate", "job", "completed", { runtime: "node", image: "storefront-api", since: ago(3 * HOUR), reason: "finished with exit code 0 after 4 s" }),
  node("storefront", "postgres", "database", "running", { product: "postgresql", image: "postgres:16-alpine", ports: [5432], restarts: 0, cpu: 9.6, memory: 96 * MB, since: ago(3 * HOUR) }),
  node("storefront", "redis", "cache", "running", { product: "redis", image: "redis:7-alpine", ports: [6379], restarts: 0, cpu: 1.1, memory: 11 * MB, since: ago(3 * HOUR) }),
  node("storefront", "rabbitmq", "queue", "running", { product: "rabbitmq", image: "rabbitmq:4-management", ports: [5672, 15672], restarts: 0, cpu: 2.3, memory: 128 * MB, since: ago(3 * HOUR) }),

  node("payments", "payments-api", "service", "running", { runtime: "go", image: "ghcr.io/shop/payments-api:dev", ports: [9000], restarts: 0, cpu: 6.4, memory: 38 * MB, since: ago(51 * MIN), telemetry: true }),
  node("payments", "fraud-check", "service", "running", { runtime: "python", image: "ghcr.io/shop/fraud-check:dev", ports: [9100], restarts: 0, cpu: 22, memory: 312 * MB, since: ago(51 * MIN), telemetry: true }),
  node("payments", "ledger-db", "database", "running", { product: "postgresql", image: "postgres:16-alpine", ports: [5433], restarts: 0, cpu: 3.1, memory: 71 * MB, since: ago(51 * MIN) }),
  node("payments", "webhook-relay", "worker", "absent", { runtime: "go", reason: "in payments/compose.yaml, but never created" }),

  node("search", "search-api", "service", "running", { runtime: "java", image: "shop/search-api:dev", ports: [8090], replicas: { ready: 3, want: 3 }, restarts: 0, cpu: 17, memory: 486 * MB, since: ago(38 * MIN), telemetry: true }),
  node("search", "indexer", "worker", "failing", { runtime: "java", image: "shop/indexer:dev", replicas: { ready: 0, want: 1 }, restarts: 12, cpu: 0, memory: 0, since: ago(2 * MIN), reason: "crash loop: killed for using more than 512 MB of memory (exit code 137)" }),
  node("search", "opensearch", "search", "starting", { product: "opensearch", image: "opensearchproject/opensearch:2.19.1", ports: [9200], replicas: { ready: 1, want: 2 }, restarts: 1, cpu: 64, memory: 1340 * MB, since: ago(7 * MIN), reason: "1 of 2 pods is ready" }),

  node("platform", "otel-collector", "collector", "running", { product: "opentelemetry", image: "otel/opentelemetry-collector-contrib:0.121.0", ports: [4317, 4318], restarts: 0, cpu: 2.8, memory: 84 * MB, since: ago(5 * HOUR) }),
  node("platform", "grafana", "observability", "running", { product: "grafana", image: "grafana/grafana:11.5.2", ports: [3001], restarts: 0, cpu: 0.9, memory: 102 * MB, since: ago(5 * HOUR) }),
  node("platform", "keycloak", "identity", "running", { product: "keycloak", image: "quay.io/keycloak/keycloak:26.1", ports: [8081], restarts: 0, cpu: 1.7, memory: 612 * MB, since: ago(5 * HOUR) }),
  node("platform", "minio", "storage", "running", { product: "minio", image: "cgr.dev/chainguard/minio", ports: [9001], restarts: 0, cpu: 0.4, memory: 88 * MB, since: ago(5 * HOUR) }),
  node("platform", "mailpit", "mail", "running", { product: "mailpit", image: "axllent/mailpit:v1.22", ports: [8025], restarts: 0, cpu: 0.1, memory: 17 * MB, since: ago(5 * HOUR) }),

  node("instance", "admin", "process", "running", { runtime: "node", ports: [5173], cpu: 2.2, memory: 205 * MB, since: ago(18 * MIN) }),
  { id: "customers-db", name: "customers-db", kind: "external", product: "postgresql", status: "running", reason: "customers-db.eu-west-1.rds.amazonaws.com:5432, seen because fraud-check calls it" },
];

const traced = (from: string, to: string, rps: number, errors: number, p50: number, p95: number): AppEdge => ({ id: `${from}>${to}`, from, to, source: "traces", rps, errors, p50, p95 });
const edge = (source: EdgeSource) => (from: string, to: string): AppEdge => ({ id: `${from}>${to}`, from, to, source });
const socket = edge("sockets"), declared = edge("declared");

const TELEMETRY = ["gateway", "web", "api", "orders", "order-worker"].map((n) => `storefront/${n}`).concat("payments/payments-api", "payments/fraud-check", "search/search-api");

const edges: AppEdge[] = [
  traced("storefront/gateway", "storefront/web", 2.6, 0, 24, 61),
  traced("storefront/gateway", "storefront/api", 14.2, 0.06, 74, 1240),
  traced("storefront/web", "storefront/api", 2.6, 0, 14, 38),
  traced("storefront/api", "storefront/postgres", 48, 0, 1.6, 7.2),
  traced("storefront/api", "storefront/redis", 21, 0, 0.6, 1.8),
  traced("storefront/api", "storefront/orders", 3.1, 0.13, 144, 2116),
  traced("storefront/api", "search/search-api", 1.9, 0.21, 212, 3010),
  traced("storefront/orders", "storefront/postgres", 9.4, 0, 2.1, 8.8),
  traced("storefront/orders", "payments/payments-api", 3.1, 0.13, 93, 2084),
  traced("storefront/orders", "storefront/rabbitmq", 2.7, 0, 1.9, 4.2),
  traced("storefront/rabbitmq", "storefront/order-worker", 2.7, 0, 44, 96),
  traced("storefront/order-worker", "storefront/postgres", 5.4, 0, 2.4, 9.1),
  traced("payments/payments-api", "payments/fraud-check", 3.1, 0, 52, 1890),
  traced("payments/payments-api", "payments/ledger-db", 6.2, 0.08, 3.4, 2004),
  traced("payments/fraud-check", "customers-db", 3.1, 0, 31, 1810),
  traced("search/search-api", "search/opensearch", 1.9, 0.21, 188, 3000),
  socket("instance/admin", "storefront/api"),
  socket("instance/admin", "platform/keycloak"),
  socket("platform/keycloak", "storefront/postgres"),
  socket("storefront/order-worker", "platform/mailpit"),
  socket("search/indexer", "search/opensearch"),
  declared("storefront/email-worker", "storefront/rabbitmq"),
  declared("storefront/email-worker", "platform/mailpit"),
  declared("storefront/migrate", "storefront/postgres"),
  declared("storefront/api", "platform/minio"),
  declared("payments/webhook-relay", "payments/payments-api"),
  ...TELEMETRY.map((from) => ({ ...socket(from, "platform/otel-collector"), plumbing: true })),
];

export const APP: App = {
  groups: [
    { id: "storefront", name: "storefront", kind: "compose", where: "compose.yaml" },
    { id: "payments", name: "payments", kind: "compose", where: "payments/compose.yaml" },
    { id: "search", name: "search", kind: "kubernetes", where: "minikube" },
    { id: "platform", name: "platform", kind: "compose", where: "platform/compose.yaml" },
    { id: "instance", name: "This instance", kind: "instance" },
  ],
  nodes,
  edges,
};

export const SOURCES: Sources = { engine: "own", clusters: [{ name: "minikube", context: "minikube", state: "on" }], telemetry: "receiving", helper: "ready" };

// ---- traces ------------------------------------------------------------------------

interface Spec { node: string; name: string; kind: Span["kind"]; at: number; d: number; a?: Record<string, string>; peer?: string; error?: string; c?: Spec[] }

const G = "storefront/gateway", WEB = "storefront/web", API = "storefront/api", ORDERS = "storefront/orders", WORKER = "storefront/order-worker", PG = "storefront/postgres", REDIS = "storefront/redis",
  MQ = "storefront/rabbitmq", PAY = "payments/payments-api", FRAUD = "payments/fraud-check", LEDGER = "payments/ledger-db", SEARCH = "search/search-api", OS = "search/opensearch", CUSTOMERS = "customers-db";

const http = (method: string, route: string, status: number, more: Record<string, string> = {}) => ({ "http.request.method": method, "http.route": route, "http.response.status_code": String(status), ...more });
const sql = (host: string, db: string, text: string) => ({ "db.system.name": "postgresql", "db.namespace": db, "db.query.text": text, "server.address": host, "server.port": "5432" });
const query = (from: string, db: string, name: string, text: string, at: number, d: number, more: Partial<Spec> = {}): Spec => ({ node: from, name, kind: "client", at, d, peer: db, a: sql(db.split("/").pop()!, db === LEDGER ? "ledger" : db === CUSTOMERS ? "customers" : "shop", text), ...more });
const cache = (from: string, command: string, key: string, at: number, d: number): Spec => ({ node: from, name: command, kind: "client", at, d, peer: REDIS, a: { "db.system.name": "redis", "db.query.text": `${command} ${key}`, "server.address": "redis", "server.port": "6379" } });

type Plan = "ok" | "declined" | "locked" | "slow-fraud";

function checkout(i: number, plan: Plan): Spec {
  const user = 1040 + i * 7, order = 88210 + i;
  const fraud = plan === "slow-fraud" ? 1880 : 46 + (i % 5) * 6;
  const ledger = plan === "locked" ? 2000 : 9;
  const pay = 12 + fraud + 8 + (plan === "declined" ? 4 : ledger) + 6;
  const failed = plan === "declined" || plan === "locked";
  const status = plan === "locked" ? 500 : plan === "declined" ? 402 : 201;
  const why = plan === "locked" ? "ledger-db: canceling statement due to lock timeout" : "card declined: insufficient funds";
  const created = 34 + pay, total = created + (failed ? 6 : 22);
  return {
    node: G, name: "POST /checkout", kind: "server", at: 0, d: total + 16, error: failed ? `upstream returned ${status}` : undefined,
    a: http("POST", "/checkout", status, { "url.path": "/checkout", "client.address": "172.22.0.1", "user_agent.original": "Mozilla/5.0 (X11; Linux x86_64) Chrome/156.0" }),
    c: [{
      node: API, name: "POST /checkout", kind: "server", at: 2, d: total + 12, error: failed ? `orders returned ${status}` : undefined,
      a: http("POST", "/checkout", status, { "enduser.id": String(user), "http.request.header.authorization": "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzYW1wbGUifQ.c2FtcGxlLXNpZ25hdHVyZQ", "http.request.header.cookie": "sid=s%3Asample-session-value", "code.function.name": "checkout.create" }),
      c: [
        cache(API, "GET", `session:${user}`, 2, 0.7),
        cache(API, "HGETALL", `cart:${user}`, 4, 0.9),
        {
          node: API, name: "POST orders:4100/orders", kind: "client", at: 7, d: total - 2, error: failed ? `${status}` : undefined, a: http("POST", "/orders", status, { "server.address": "orders", "server.port": "4100", "url.full": "http://orders:4100/orders" }),
          c: [{
            node: ORDERS, name: "POST /orders", kind: "server", at: 1.4, d: total - 5, error: failed ? why : undefined, a: http("POST", "/orders", status, { "order.id": String(order), "order.items": String(1 + (i % 4)) }),
            c: [
              query(ORDERS, PG, "BEGIN", "BEGIN", 2, 0.6),
              query(ORDERS, PG, "INSERT orders", "INSERT INTO orders (id, customer_id, total_cents, state) VALUES ($1, $2, $3, 'pending')", 4, 3.1),
              query(ORDERS, PG, "INSERT order_items", "INSERT INTO order_items (order_id, sku, quantity, price_cents) SELECT * FROM unnest($1::int[], $2::text[], $3::int[], $4::int[])", 9, 4.4),
              {
                node: ORDERS, name: "POST payments-api:9000/charges", kind: "client", at: 16, d: pay + 4, error: failed ? `${status}` : undefined, a: http("POST", "/charges", status, { "server.address": "payments-api", "server.port": "9000", "http.request.header.x-api-key": "sample-key-0000-1111-2222" }),
                c: [{
                  node: PAY, name: "POST /charges", kind: "server", at: 1.6, d: pay, error: failed ? why : undefined, a: http("POST", "/charges", status, { "charge.amount_cents": String(1999 + i * 350), "charge.currency": "EUR", "card.number": "4242424242424242" }),
                  c: [
                    {
                      node: PAY, name: "POST fraud-check:9100/score", kind: "client", at: 5, d: fraud + 6, a: http("POST", "/score", 200, { "server.address": "fraud-check", "server.port": "9100" }),
                      c: [{
                        node: FRAUD, name: "POST /score", kind: "server", at: 1.5, d: fraud + 2, a: http("POST", "/score", 200, { "fraud.score": plan === "slow-fraud" ? "0.41" : "0.07", "fraud.model": "gbm-2026-11" }),
                        c: [
                          query(FRAUD, CUSTOMERS, "SELECT customers", "SELECT id, created_at, chargebacks, country FROM customers WHERE id = %s", 3, fraud - 22),
                          { node: FRAUD, name: "model.predict", kind: "internal", at: fraud - 17, d: 16, a: { "code.function.name": "fraud.model.predict", "fraud.features": "48" } },
                        ],
                      }],
                    },
                    ...(plan === "declined" ? [] : [query(PAY, LEDGER, "UPDATE accounts", "UPDATE accounts SET balance_cents = balance_cents - $1 WHERE id = $2", 14 + fraud, ledger, plan === "locked" ? { error: "canceling statement due to lock timeout" } : {})]),
                  ],
                }],
              },
              ...(failed ? [query(ORDERS, PG, "ROLLBACK", "ROLLBACK", pay + 22, 0.8)] : [
                query(ORDERS, PG, "COMMIT", "COMMIT", pay + 22, 5.2),
                {
                  node: ORDERS, name: "send order.placed", kind: "producer" as const, at: pay + 29, d: 2.1, peer: MQ, a: { "messaging.system.name": "rabbitmq", "messaging.destination.name": "order.placed", "messaging.message.body.size": "612" },
                  c: [{
                    node: WORKER, name: "process order.placed", kind: "consumer" as const, at: 14 + (i % 3) * 9, d: 38, peer: undefined, a: { "messaging.system.name": "rabbitmq", "messaging.destination.name": "order.placed", "messaging.rabbitmq.redelivered": "false" },
                    c: [
                      query(WORKER, PG, "SELECT orders", "SELECT * FROM orders WHERE id = $1", 2, 2.2),
                      { node: WORKER, name: "render receipt", kind: "internal" as const, at: 6, d: 19, a: { "template.name": "receipt.mjml" } },
                      query(WORKER, PG, "UPDATE orders", "UPDATE orders SET state = 'confirmed', confirmed_at = now() WHERE id = $1", 28, 3.4),
                    ],
                  }],
                },
              ]),
            ],
          }],
        },
      ],
    }],
  };
}

/** One query for the page, then one more for each product on it. */
function products(i: number): Spec {
  const each = 5.1 + (i % 4) * 0.8, n = 40, list = 9 + (i % 3) * 2;
  const total = 6 + list + n * each + 9;
  return {
    node: G, name: "GET /products", kind: "server", at: 0, d: total + 8, a: http("GET", "/products", 200, { "url.query": `page=${1 + (i % 3)}`, "client.address": "172.22.0.1" }),
    c: [{
      node: API, name: "GET /products", kind: "server", at: 2, d: total + 4, a: http("GET", "/products", 200, { "code.function.name": "products.list" }),
      c: [
        cache(API, "GET", `products:page:${1 + (i % 3)}`, 1.5, 0.6),
        query(API, PG, "SELECT products", "SELECT id, sku, name FROM products ORDER BY name LIMIT 40 OFFSET $1", 4, list),
        ...Array.from({ length: n }, (_, k) => query(API, PG, "SELECT prices", "SELECT amount_cents, currency FROM prices WHERE sku = $1 AND valid_from <= now() ORDER BY valid_from DESC LIMIT 1", 5 + list + k * each, each - 0.9 - (k % 5) * 0.3)),
        { node: API, name: "serialize", kind: "internal", at: 6 + list + n * each, d: 5, a: { "products.count": "40" } },
      ],
    }],
  };
}

function search(i: number, timeout: boolean): Spec {
  const d = timeout ? 3000 : 90 + (i % 6) * 42;
  const q = ["blue mug", "linen shirt", "desk lamp", "notebook a5", "rain jacket"][i % 5]!;
  return {
    node: G, name: "GET /search", kind: "server", at: 0, d: d + 26, error: timeout ? "upstream returned 504" : undefined, a: http("GET", "/search", timeout ? 504 : 200, { "url.query": `q=${encodeURIComponent(q)}` }),
    c: [{
      node: API, name: "GET /search", kind: "server", at: 2, d: d + 22, error: timeout ? "search-api did not answer in 3000 ms" : undefined, a: http("GET", "/search", timeout ? 504 : 200, { "search.query": q }),
      c: [{
        node: SEARCH, name: "GET /v1/search", kind: "server", at: 5, d: d + 12, error: timeout ? "opensearch: SocketTimeoutException: 3,000 milliseconds timeout" : undefined, a: http("GET", "/v1/search", timeout ? 504 : 200, { "k8s.pod.name": `search-api-6c9f7d5b8-${["x2kqp", "h8wzn", "p4rtl"][i % 3]}`, "thread.name": `http-nio-8090-exec-${1 + (i % 8)}` }),
        c: [{ node: SEARCH, name: "search products", kind: "client", at: 4, d, peer: OS, error: timeout ? "3,000 milliseconds timeout on connection http-outgoing-4" : undefined, a: { "db.system.name": "opensearch", "db.operation.name": "search", "db.collection.name": "products", "server.address": "opensearch", "server.port": "9200" } }],
      }],
    }],
  };
}

function home(i: number): Spec {
  const d = 18 + (i % 5) * 6;
  return {
    node: G, name: "GET /", kind: "server", at: 0, d: d + 12, a: http("GET", "/", 200),
    c: [{
      node: WEB, name: "GET /", kind: "server", at: 1.5, d: d + 9, a: http("GET", "/", 200, { "next.route": "/", "next.rsc": "true" }),
      c: [{ node: API, name: "GET /home", kind: "server", at: 4, d: d - 6, a: http("GET", "/home", 200), c: [cache(API, "GET", "home:v3", 2, 0.6), query(API, PG, "SELECT banners", "SELECT id, title, image_url FROM banners WHERE active ORDER BY position", 4, 2.2)] }],
    }],
  };
}

function cart(i: number): Spec {
  return {
    node: G, name: "PUT /cart", kind: "server", at: 0, d: 13 + (i % 4), a: http("PUT", "/cart", 204),
    c: [{ node: API, name: "PUT /cart", kind: "server", at: 2, d: 9 + (i % 4), a: http("PUT", "/cart", 204), c: [query(API, PG, "SELECT stock", "SELECT quantity FROM stock WHERE sku = $1", 2, 1.7), cache(API, "HSET", `cart:${1040 + i * 7}`, 5, 0.8)] }],
  };
}

function orderPage(i: number): Spec {
  return {
    node: G, name: "GET /orders/:id", kind: "server", at: 0, d: 31 + (i % 3) * 4, a: http("GET", "/orders/:id", 200, { "url.path": `/orders/${88200 + i}` }),
    c: [{
      node: API, name: "GET /orders/:id", kind: "server", at: 2, d: 27 + (i % 3) * 4, a: http("GET", "/orders/:id", 200),
      c: [{ node: ORDERS, name: "GET /orders/:id", kind: "server", at: 4, d: 19 + (i % 3) * 4, a: http("GET", "/orders/:id", 200), c: [query(ORDERS, PG, "SELECT orders", "SELECT * FROM orders WHERE id = $1", 2, 1.9), query(ORDERS, PG, "SELECT order_items", "SELECT * FROM order_items WHERE order_id = $1", 5, 3.3)] }],
    }],
  };
}

/** What was requested, seconds before NOW, and how it went. */
const REQUESTS: [seconds: number, make: (i: number) => Spec][] = [
  [4, home], [9, products], [15, (i) => checkout(i, "ok")], [21, cart], [33, (i) => search(i, true)], [41, home], [58, (i) => checkout(i, "locked")], [66, orderPage], [79, cart], [92, products],
  [104, (i) => search(i, false)], [118, (i) => checkout(i, "ok")], [131, home], [147, (i) => checkout(i, "declined")], [160, cart], [178, (i) => search(i, true)], [195, products], [214, (i) => checkout(i, "slow-fraud")], [229, orderPage], [246, home],
  [263, cart], [281, (i) => search(i, false)], [302, (i) => checkout(i, "ok")], [325, home], [347, products], [366, (i) => search(i, true)], [389, cart], [412, (i) => checkout(i, "ok")], [437, orderPage], [458, home],
  [486, (i) => search(i, false)], [511, (i) => checkout(i, "ok")], [539, products], [571, home], [602, (i) => checkout(i, "locked")], [640, cart], [677, (i) => search(i, false)], [719, (i) => checkout(i, "ok")], [764, orderPage], [812, home], [861, (i) => search(i, false)],
];

/** Hex digits that look like an id, from numbers alone. */
function id(a: number, b: number, length: number): string {
  let out = "", x = (a * 2654435761 + b * 40503 + 12345) >>> 0;
  while (out.length < length) {
    x = (Math.imul(x ^ (x >>> 15), 2246822519) + 3266489917) >>> 0;
    out += x.toString(16).padStart(8, "0");
  }
  return out.slice(0, length);
}

function build(i: number, seconds: number, spec: Spec): Trace {
  const spans: Span[] = [];
  const add = (s: Spec, from: number, parent?: string) => {
    const at = from + s.at, span: Span = { id: id(i + 1, spans.length + 1, 16), node: s.node, name: s.name, kind: s.kind, start: round(at), duration: round(s.d), attributes: s.a ?? {} };
    if (parent) span.parent = parent;
    if (s.error) span.error = s.error;
    if (s.peer) span.peer = s.peer;
    spans.push(span);
    for (const c of s.c ?? []) add(c, at, span.id);
  };
  add(spec, 0);
  const root = spans[0]!;
  return { id: id(i + 1, 0, 32), name: root.name, time: ago(seconds * 1000), duration: round(Math.max(...spans.map((s) => s.start + s.duration))), error: spans.some((s) => s.error), spans };
}
const round = (ms: number) => Math.round(ms * 100) / 100;

/** Newest first. */
export const TRACES: Trace[] = REQUESTS.map(([seconds, make], i) => build(i, seconds, make(i)));

// ---- logs --------------------------------------------------------------------------

const line = (time: number, n: string, level: LogLine["level"], text: string, traceId?: string): LogLine => (traceId ? { time, node: n, level, text, traceId } : { time, node: n, level, text });

const LOCKED = `charge failed: update accounts: ERROR: canceling statement due to lock timeout (SQLSTATE 55P03)
goroutine 8121 [running]:
github.com/shop/payments/internal/ledger.(*Store).Debit(0xc0003a2000, {0x1a2b3c0, 0xc0004d1e30}, 0x15a4, 0x7cf)
	/src/internal/ledger/store.go:118 +0x2f4
github.com/shop/payments/internal/charge.(*Service).Create(0xc00021c0c0, {0x1a2b3c0, 0xc0004d1e30}, {0xc0005a6000, 0x24})
	/src/internal/charge/service.go:74 +0x61c
github.com/shop/payments/internal/http.(*Server).postCharge(0xc0001be000, {0x1a28f00, 0xc0002620e0}, 0xc00047a500)
	/src/internal/http/charge.go:41 +0x1d5
net/http.HandlerFunc.ServeHTTP(...)
	/usr/local/go/src/net/http/server.go:2294`;
const UPSTREAM = (status: number, why: string) => `PaymentError: payments-api returned ${status}: ${why}
    at PaymentsClient.charge (/app/dist/payments/client.js:88:13)
    at process.processTicksAndRejections (node:internal/process/task_queues:105:5)
    at async OrderService.create (/app/dist/orders/service.js:142:22)
    at async /app/dist/http/routes.js:57:19`;
const TIMEOUT = `java.net.SocketTimeoutException: 3,000 milliseconds timeout on connection http-outgoing-4 [ACTIVE]
	at org.apache.hc.core5.io.SocketTimeoutExceptionFactory.create(SocketTimeoutExceptionFactory.java:50)
	at org.apache.hc.core5.http.impl.nio.AbstractHttp1StreamDuplexer.onTimeout(AbstractHttp1StreamDuplexer.java:407)
	at org.opensearch.client.RestClient.performRequest(RestClient.java:312)
	at com.shop.search.ProductIndex.search(ProductIndex.java:91)
	at com.shop.search.SearchController.get(SearchController.java:44)
	... 28 common frames omitted`;
const OOM = `java.lang.OutOfMemoryError: Java heap space
	at java.base/java.util.Arrays.copyOf(Arrays.java:3541)
	at java.base/java.lang.AbstractStringBuilder.ensureCapacityInternal(AbstractStringBuilder.java:242)
	at com.shop.indexer.CatalogReader.readAll(CatalogReader.java:63)
	at com.shop.indexer.Main.main(Main.java:29)`;
/** One line of about 2,600 characters, as OpenSearch writes them. */
const LONG = `{"type":"json_logger","level":"WARN","component":"o.o.c.r.a.DiskThresholdMonitor","cluster.name":"shop","node.name":"opensearch-0","message":"high disk watermark [90%] exceeded on [opensearch-0], shards will be relocated away from this node","shards":[${Array.from({ length: 26 }, (_, i) => `{"index":"products-2026.12.${String(5 + i).padStart(2, "0")}","shard":${i % 5},"primary":${i % 2 === 0},"bytes":${418_000_000 + i * 7_310_221}}`).join(",")}]}`;

/** What the services said about a request. */
function saidBy(t: Trace, i: number): LogLine[] {
  const out: LogLine[] = [];
  for (const s of t.spans) {
    if (s.kind === "consumer") {
      out.push(line(t.time + s.start, WORKER, "info", `received order.placed order=${88210 + i}`, t.id), line(t.time + s.start + s.duration, WORKER, "info", `order ${88210 + i} confirmed, receipt queued`, t.id));
      continue;
    }
    if (s.kind !== "server" || s.node === WEB) continue;
    const status = Number(s.attributes["http.response.status_code"]);
    const level = status >= 500 ? "error" : status >= 400 ? "warn" : "info";
    const end = t.time + s.start + s.duration;
    if (s.node === G) out.push(line(end, G, status >= 500 ? "error" : "info", `172.22.0.1 "${s.name} HTTP/1.1" ${status} ${1200 + i * 13} rt=${(s.duration / 1000).toFixed(3)}`, t.id));
    else if (s.node === API) out.push(line(end, API, level, `${s.name} ${status} ${s.duration.toFixed(0)}ms user=${1040 + i * 7}`, t.id));
    else if (s.node === ORDERS && s.error) out.push(line(end, ORDERS, "error", UPSTREAM(status, s.error), t.id));
    else if (s.node === ORDERS) out.push(line(end, ORDERS, "info", `${s.name} ${status} ${s.duration.toFixed(0)}ms`, t.id));
    else if (s.node === PAY && status === 500) out.push(line(end, PAY, "error", LOCKED, t.id));
    else if (s.node === PAY) out.push(line(end, PAY, level, status === 402 ? `charge declined order=${88210 + i} reason=insufficient_funds` : `charge accepted order=${88210 + i} amount=${s.attributes["charge.amount_cents"]} EUR`, t.id));
    else if (s.node === FRAUD) out.push(line(end, FRAUD, s.duration > 1000 ? "warn" : "info", s.duration > 1000 ? `score=0.41 took ${s.duration.toFixed(0)} ms: slow query on customers-db` : `score=0.07 took ${s.duration.toFixed(0)} ms`, t.id));
    else if (s.node === SEARCH && s.error) out.push(line(end, SEARCH, "error", TIMEOUT, t.id));
    else if (s.node === SEARCH) out.push(line(end, SEARCH, "info", `search q="${t.spans[1]?.attributes["search.query"]}" hits=${12 + i} took=${s.duration.toFixed(0)}ms`, t.id));
  }
  return out;
}

/** What is said without a request: [who, every so many seconds, first, what]. */
const CHATTER: [node: string, every: number, first: number, say: (i: number) => [LogLine["level"], string]][] = [
  [API, 8, 3, (i) => (i % 36 < 30 ? ["warn", "GET /healthz 503 2ms: dependency search is not ready"] : ["info", "GET /healthz 200 2ms"])],
  [API, 150, 40, () => ["debug", "pool: connecting to postgres://shop:sample-password@postgres:5432/shop?sslmode=disable (4 idle, 6 in use)"]],
  [FRAUD, 45, 12, (i) => ["debug", `refreshed 48 features for ${120 + i * 3} customers in ${14 + (i % 7)} ms`]],
  [PG, 240, 31, (i) => ["info", `LOG:  checkpoint complete: wrote ${41 + i * 9} buffers (0.3%); 0 WAL file(s) added, 0 removed, 0 recycled; write=4.1${i} s, sync=0.01 s, total=4.2${i} s`]],
  [LEDGER, 280, 55, (i) => (i % 2 ? ["info", "LOG:  checkpoint starting: time"] : ["error", "ERROR:  canceling statement due to lock timeout\nCONTEXT:  while updating tuple (0,14) in relation \"accounts\"\nSTATEMENT:  UPDATE accounts SET balance_cents = balance_cents - $1 WHERE id = $2"])],
  [REDIS, 300, 20, (i) => ["info", `1:M * ${i % 2 ? "Background saving terminated with success" : "100 changes in 300 seconds. Saving..."}`]],
  [MQ, 220, 70, (i) => ["info", `[info] <0.${812 + i}.0> connection <0.${812 + i}.0> (172.22.0.9:${40112 + i} -> 172.22.0.4:5672): user 'guest' authenticated and granted access to vhost '/'`]],
  ["search/indexer", 75, 8, (i) => (i % 2 ? ["info", `indexer 0.9.4 starting, reading catalog from s3://catalog/full.json (${412 + i} MB)`] : ["error", OOM])],
  [OS, 130, 26, (i) => (i % 3 ? ["info", `[o.o.m.j.JvmGcMonitorService] [opensearch-0] [gc][${418 + i}] overhead, spent [${310 + i * 11}ms] collecting in the last [1s]`] : ["warn", LONG])],
  ["platform/otel-collector", 25, 5, (i) => ["info", `info\tTraces\t{"resource": {"service.name": "otelcol"}, "exporter": "debug", "resource spans": ${2 + (i % 4)}, "spans": ${61 + ((i * 17) % 90)}}`]],
  ["platform/keycloak", 210, 90, (i) => ["info", `type="LOGIN", realmId="shop", clientId="admin", userId="${id(7, i, 8)}", ipAddress="172.22.0.1", access_token="sample-access-token-${i}00000"`]],
  ["platform/grafana", 180, 60, () => ["info", 'logger=cleanup t=2026-12-31T10:40:11Z level=info msg="Completed cleanup jobs" duration=11.4ms']],
  ["instance/admin", 160, 35, (i) => ["info", `[vite] hmr update /src/pages/${["orders", "customers", "stock"][i % 3]}.tsx`]],
  [WEB, 60, 17, (i) => ["info", ` GET / 200 in ${27 + (i % 6) * 4}ms (compile: ${2 + (i % 3)}ms, render: ${20 + (i % 6) * 3}ms)`]],
];

const WINDOW = 15 * 60;
function chatter(seconds: number, end: number): LogLine[] {
  const out: LogLine[] = [];
  for (const [n, every, first, say] of CHATTER) {
    for (let i = 0, s = first; s < seconds; i++, s += every) out.push(line(end - s * 1000, n, ...say(i)));
  }
  return out;
}
const STOPPED: LogLine[] = ["received SIGTERM, finishing 2 messages", "closed the connection to rabbitmq", "bye"].map((text, i) => line(ago(24 * MIN) - (3 - i) * 400, "storefront/email-worker", "info", text));
const MIGRATED: LogLine[] = ["applying 0041_add_price_history.sql", "applying 0042_orders_state_index.sql", "NOTICE:  index \"orders_state_idx\" already exists, skipping", "2 migrations applied in 3.8 s"].map((text, i) => line(ago(3 * HOUR) - (4 - i) * 900, "storefront/migrate", i === 2 ? "warn" : "info", text));
const byTime = (a: LogLine, b: LogLine) => a.time - b.time;

/** Oldest first. */
export const LOGS: LogLine[] = [...STOPPED, ...MIGRATED, ...chatter(WINDOW, NOW), ...TRACES.flatMap(saidBy)].sort(byTime);

/** A log of `count` lines, for a look at the speed. */
export function manyLogs(count: number): LogLine[] {
  const out: LogLine[] = [];
  for (let round = 0; out.length < count; round++) out.push(...LOGS.map((l) => ({ ...l, time: l.time - round * WINDOW * 1000 })));
  return out.sort(byTime).slice(-count);
}

const IDLE_LINES = LOGS.filter((l) => !l.traceId && l.time > ago(14 * MIN));
/** The line that nobody asked for at step `i` of a live tail. */
export const liveLine = (i: number, time: number): LogLine => ({ ...IDLE_LINES[(i * 7) % IDLE_LINES.length]!, time });

/** Request number `i` of a live run that began at `time`: one of the sample's again, with its log lines. */
export function liveTrace(i: number, time: number): { trace: Trace; logs: LogLine[] } {
  const from = TRACES[(i * 5 + 2) % TRACES.length]!, trace = { ...from, id: id(900 + i, 0, 32), time };
  return { trace, logs: LOGS.filter((l) => l.traceId === from.id).map((l) => ({ ...l, traceId: trace.id, time: l.time - from.time + time })) };
}

// ---- other shapes --------------------------------------------------------------------

const KINDS: Kind[] = ["proxy", "service", "service", "service", "worker", "service", "database", "cache", "queue", "service"];
const PRODUCT: Partial<Record<Kind, string>> = { proxy: "nginx", database: "postgresql", cache: "redis", queue: "rabbitmq" };
const MIXED: Status[] = ["running", "running", "running", "running", "running", "running", "unhealthy", "stopped", "failing", "absent"];
const NAMES = ["gateway", "catalog", "pricing", "stock", "mailer", "shipping", "db", "cache", "events", "reports"];

function project(app: App, group: string, count: number, kind: "compose" | "kubernetes", seed: number): void {
  app.groups.push({ id: group, name: group, kind, where: kind === "compose" ? `${group}/compose.yaml` : "minikube" });
  const at = (k: number) => `${group}/${NAMES[k % 10]}${k >= 10 ? `-${Math.floor(k / 10) + 1}` : ""}`;
  for (let k = 0; k < count; k++) {
    const role = KINDS[k % 10]!, status = MIXED[(k * 7 + seed) % 10]!;
    app.nodes.push({ id: at(k), name: at(k).slice(group.length + 1), group, kind: role, product: PRODUCT[role], runtime: PRODUCT[role] ? undefined : "node", status, image: PRODUCT[role] ? `${PRODUCT[role]}:latest` : `${group}-${NAMES[k % 10]}`, replicas: kind === "kubernetes" ? { ready: status === "running" ? 2 : 0, want: 2 } : undefined, since: ago((5 + k) * MIN) });
    if (k % 10 >= 1 && k % 10 <= 3) app.edges.push(traced(at(k - (k % 10)), at(k), 20 + k * 3, 0, 12, 40));
    if (k % 10 >= 6 && k % 10 <= 8) app.edges.push(traced(at(k - 5), at(k), 30, k % 10 === 8 ? 0.1 : 0, 3, 14));
    if (k % 10 === 5) app.edges.push(socket(at(k - 3), at(k)));
    if (k % 10 === 4 || k % 10 === 9) app.edges.push(declared(at(k), at(k - (k % 10) + 1)));
    if (k >= 10 && k % 10 === 0) app.edges.push(traced(at(k - 9), at(k), 6, 0, 18, 70));
  }
}
function make(fill: (app: App) => void): App {
  const app: App = { groups: [], nodes: [], edges: [] };
  fill(app);
  const known = new Set(app.nodes.map((n) => n.id));
  return { ...app, edges: app.edges.filter((e) => known.has(e.from) && known.has(e.to)) };
}

/** Six projects of ten. */
export const PROJECTS_60: App = make((app) => {
  for (let g = 0; g < 6; g++) project(app, `project-${g + 1}`, 10, g % 3 === 2 ? "kubernetes" : "compose", g);
});
/** Sixty workloads in one namespace. */
export const FLAT_60: App = make((app) => project(app, "shop", 60, "kubernetes", 0));
/** Twenty small projects of three. */
export const SMALL_60: App = make((app) => {
  for (let g = 0; g < 20; g++) project(app, `team-${String(g + 1).padStart(2, "0")}`, 3, "compose", g);
});
/** Nine services that all use three stores, and a collector: 13 containers with 44 lines between them. */
export const DENSE: App = make((app) => {
  app.groups.push({ id: "shop", name: "shop", kind: "compose", where: "compose.yaml" });
  const services = NAMES.slice(0, 10).filter((n) => n !== "db").map((n) => (n === "cache" ? "users" : n === "events" ? "billing" : n));
  for (const s of services) app.nodes.push(node("shop", s, s === "gateway" ? "proxy" : "service", "running", { product: s === "gateway" ? "nginx" : undefined, runtime: s === "gateway" ? undefined : "node", telemetry: true, since: ago(HOUR) }));
  app.nodes.push(node("shop", "postgres", "database", "running", { product: "postgresql" }), node("shop", "redis", "cache", "running", { product: "redis" }), node("shop", "rabbitmq", "queue", "running", { product: "rabbitmq" }), node("shop", "otel-collector", "collector", "running", { product: "opentelemetry" }));
  services.forEach((s, i) => {
    for (const store of ["postgres", "redis", "rabbitmq"]) app.edges.push(traced(`shop/${s}`, `shop/${store}`, 10 + i, i === 4 ? 0.07 : 0, 2, 9));
    app.edges.push({ ...socket(`shop/${s}`, "shop/otel-collector"), plumbing: true });
    if (i) app.edges.push(traced(`shop/${services[(i - 1) >> 1]}`, `shop/${s}`, 12, 0, 20, 80));
  });
});
/** One container and nothing else. */
export const ONE: App = { groups: [{ id: "web", name: "web", kind: "compose", where: "compose.yaml" }], nodes: [node("web", "web", "web", "running", { runtime: "node", image: "web-web", ports: [3000], since: ago(9 * MIN), cpu: 1.2, memory: 96 * MB })], edges: [] };
/** The usual first look: containers, no telemetry, no connection seen yet. */
export const NO_EDGES: App = { ...APP, nodes: APP.nodes.filter((n) => n.group === "storefront" || n.group === "payments").map((n) => ({ ...n, telemetry: false })), groups: APP.groups.slice(0, 2), edges: [] };
/** Connections found by looking at sockets only: no numbers anywhere. */
export const SOCKETS_ONLY: App = { ...APP, nodes: APP.nodes.map((n) => ({ ...n, telemetry: false })), edges: APP.edges.filter((e) => !e.plumbing).map((e) => (e.source === "declared" ? e : socket(e.from, e.to))) };
/** Nothing could be recognised. */
export const NO_KINDS: App = { ...APP, nodes: APP.nodes.map((n) => ({ ...n, kind: n.kind === "external" || n.kind === "process" ? n.kind : "unknown", product: undefined, runtime: undefined })) };
/** Names as long as people make them. */
export const LONG_NAMES: App = {
  groups: [{ id: "platform-services-integration", name: "platform-services-integration", kind: "kubernetes", where: "minikube" }],
  nodes: ["edge-gateway-nginx-ingress-controller", "customer-notification-preferences-service", "warehouse-inventory-reconciliation-worker", "primary-postgresql-with-timescale-extension"].map((name, i) => node("platform-services-integration", name, (["proxy", "service", "worker", "database"] as const)[i]!, (["running", "unhealthy", "running", "running"] as const)[i]!, {
    image: `registry.gitlab.example.com/company/platform/services/${name}:2026.12.31-build.4821-g5d3a138e`, reason: i === 1 ? "readiness probe failing: Get \"http://10.244.0.31:8080/internal/health/readiness\": context deadline exceeded" : undefined, replicas: { ready: i === 1 ? 0 : 1, want: 1 }, product: (["nginx", undefined, undefined, "postgresql"] as const)[i], ports: [8080 + i],
  })),
  edges: [traced("platform-services-integration/edge-gateway-nginx-ingress-controller", "platform-services-integration/customer-notification-preferences-service", 3, 0.2, 40, 400), socket("platform-services-integration/customer-notification-preferences-service", "platform-services-integration/primary-postgresql-with-timescale-extension"), socket("platform-services-integration/warehouse-inventory-reconciliation-worker", "platform-services-integration/primary-postgresql-with-timescale-extension")],
};
export const EMPTY: App = { groups: [], nodes: [], edges: [] };

export const APPS = { shop: APP, projects60: PROJECTS_60, flat60: FLAT_60, small60: SMALL_60, dense: DENSE, one: ONE, noEdges: NO_EDGES, socketsOnly: SOCKETS_ONLY, noKinds: NO_KINDS, longNames: LONG_NAMES, empty: EMPTY } satisfies Record<string, App>;

/** What fills the panel when there is no map to show. */
export const SITUATIONS: Record<string, Situation> = {
  noInstance: { state: "no-instance" },
  stopped: { state: "instance-stopped", instance: "checkout-fix" },
  starting: { state: "instance-starting", instance: "checkout-fix", step: "running postStartCommand" },
  rebuilding: { state: "instance-starting", instance: "checkout-fix", rebuilding: true, step: "building the image" },
  noEngine: { state: "no-engine", instance: "checkout-fix" },
  nothingRunning: { state: "nothing-running", files: [{ path: "compose.yaml", services: ["gateway", "web", "api", "orders", "order-worker", "email-worker", "migrate", "postgres", "redis", "rabbitmq"] }, { path: "payments/compose.yaml", services: ["payments-api", "fraud-check", "ledger-db", "webhook-relay"] }, { path: "platform/compose.yaml", services: ["otel-collector", "grafana", "keycloak", "minio", "mailpit"] }] },
  nothingFound: { state: "nothing-running", files: [] },
  denied: { state: "denied", user: "vscode", socket: "/var/run/docker.sock" },
  clusterOff: { state: "cluster-off", cluster: "minikube", canStart: true },
  helperStarting: { state: "helper-starting", step: "copying the helper into the instance" },
  helperFailed: { state: "helper-failed", error: "exec /usr/bin/fleet appview: no space left on device" },
};

/** The knowledge behind the map, by what fleet found. */
export const SOURCE_VARIANTS: Record<string, Sources> = {
  receiving: SOURCES,
  nothingListening: { ...SOURCES, telemetry: "nothing-listening" },
  noneSeen: { ...SOURCES, telemetry: "none-seen" },
  encrypted: { ...SOURCES, telemetry: "encrypted" },
  denied: { engine: "denied", telemetry: "none-seen", helper: "ready" },
  shared: { ...SOURCES, engine: "shared" },
  clusterOff: { ...SOURCES, clusters: [{ name: "minikube", context: "minikube", state: "off" }] },
};
