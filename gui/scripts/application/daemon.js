// An in-browser daemon for exercising failure, recovery and cancellation in
// the production renderer. All state, including prefs, belongs to this page.
(() => {
  if (location.protocol !== "http:" || location.pathname.endsWith("popout.html")) return;
  const instances = ["box", "worker", "stopped", "starting", "rebuild", "failed", "empty", "denied", "cluster", "new", "old", "gone", "remote", "files", "quiet", "kube", "waiting", "signals"];
  const status = { stopped: "STOPPED", starting: "STARTING", rebuild: "REBUILDING", failed: "FAILED" };
  const rows = instances.map((name) => ({
    name, status: "INSTANCE_STATUS_" + (status[name] ?? "RUNNING"), containerId: name + "-id",
    backend: "BACKEND_TYPE_DEVCONTAINER", automated: false, warnings: [], workflowRun: "",
  }));
  const state = { fleets: { shop: { name: "shop", remote: "file:///shop", instances: rows,
    settings: { workflows: [], agents: [], triggers: [], layoutPresets: [] } } }, groupLayouts: {} };
  const node = (id, extra = {}) => ({
    id, name: id, group: "shop", kind: "service", status: "running", actions: ["stop", "restart", "logs", "shell"],
    shell: { dockerId: "123abc" }, ports: [], published: [], since: String(Date.now() - 10_000), ...extra,
  });
  const nodes = [
    node("api", { ports: [80, 8080], published: [8080], forwardable: [80], actionToken: "api-version",
      actions: ["stop", "restart", "logs", "shell", "forward"], status: "unhealthy", since: String(Date.now() - 360_000),
      reason: "health check failing: GET /healthz returned 503 password=qa-health-marker", cause: "Health check 503" }),
    node("worker", { status: "failing", restarts: 2 }),
    node("db", { kind: "database", product: "postgresql", ports: [5432], forwardable: [5432], actions: ["stop", "restart", "logs", "shell", "forward"] }),
    node("one-off", { status: "completed", actions: ["start", "logs"] }),
    node("cache", { kind: "cache", product: "redis", status: "stopped", actions: ["start", "logs"] }),
    node("pending", { status: "absent", actions: ["start"] }),
  ];
  const groups = [{ id: "shop", name: "shop", kind: "compose", where: "compose.yaml" }];
  const edges = [{ id: "api-db", from: "api", to: "db", source: "declared" }];
  const sources = (s = {}) => ({ engine: "own", helper: "ready", user: "", detail: "", socket: "", files: [], clusters: [], ...s });
  const empty = (s = {}) => ({ snapshot: true, sources: sources(s) });
  const indexer = node("indexer", {
    group: "search", kind: "worker", status: "failing", shell: undefined, actions: ["restart", "stop", "logs", "set-kind"],
    actionToken: "original",
    cause: "Out of memory", reason: "crash loop: out of memory at 512 MiB, restarted 12 times",
    exitCode: 137, restarts: 12, replicas: { ready: 0, want: 1 },
  });
  const cluster = { context: "", name: "mini", state: "off", detail: "Cluster stopped", canStart: true, actionToken: "local" };
  let clusterRequest;
  const variants = {
    kube: { ...empty(), nodes: [indexer], groups: [{ id: "search", kind: "kubernetes", name: "search", where: "minikube" }] },
    empty: empty(), denied: empty({ engine: "denied", user: "me", socket: "/var/run/docker.sock" }),
    cluster: empty({ engine: "none", clusters: [cluster] }),
    new: empty({ helper: "starting", detail: "copying the helper" }),
    gone: empty({ helper: "failed", detail: "No space left password=qa-helper-marker" }),
    remote: empty({ engine: "none", clusters: [{ context: "staging", name: "Staging", state: "remote", detail: "" }] }),
    files: empty({ files: [{ path: "compose.yaml", services: ["api", "db"], canStart: true }, { path: "read-only.yml", services: ["x"] }] }),
    worker: { ...empty(), nodes: [node("other")], groups },
    quiet: { ...empty(), nodes: [node("new-value", { status: "future", kind: "future", actions: [] })], groups },
  };
  const calls = [], active = new Map(), listeners = new Set();
  const prefs = { welcomed: true, termWebgl: false, ...JSON.parse(sessionStorage.getItem("prefs") || "{}") };
  let ws, map, nextLine = 0;
  const send = (f) => ws.onmessage({ data: JSON.stringify(f) });
  const push = (push, d) => send({ push, d });
  const frame = (delta) => send({ id: map, ev: {
    nodes: [], groups: [], edges: [], removedNodes: [], removedGroups: [], removedEdges: [], ...delta,
  } });
  const lines = (id, node, count) => send({ id, ev: { dropped: 0, lines: Array.from({ length: count }, () => {
    nextLine++;
    return { node, time: String(Date.now() + nextLine), level: nextLine % 5 ? "info" : "error", previous: node === "indexer" && nextLine % 2 === 0,
      text: "line " + nextLine + " password=qa-log-marker", cut: 0 };
  }) } });
  const connected = (state) => push("conn", { state, gen: 1, endpoint: { key: "", kind: "local" } });
  window.fleetHost = new Proxy({
    init: { platform: "linux", nativeFrame: true, home: "/fixture", electron: "fixture", ws: "ws://fixture.invalid" },
    writeClipboard: async (text) => { fixture.copied = text; },
    onWindowState: (fn) => { listeners.add(fn); return () => listeners.delete(fn); },
  }, { get: (o, k) => k in o ? o[k] : async () => undefined });
  window.WebSocket = class {
    constructor() {
      ws = this;
      setTimeout(() => {
        this.onopen();
        push("ready", {}); connected("connected"); push("stateChanged", { state });
      }, 25);
    }
    send(raw) {
      if (typeof raw !== "string") return;
      const { id, m, p, cancel } = JSON.parse(raw);
      if (cancel) {
        if (active.delete(id)) queueMicrotask(() => send({ id, end: true }));
        return;
      }
      if (!m) return;
      calls.push({ m, p });
      let r = {};
      if (m === "app.info") r = { hostname: "fixture", platform: "linux", version: "fixture" };
      if (m === "browser.plan" && fixture.delayBrowser) {
        fixture.delayBrowser = false;
        fixture.finishBrowser = () => send({ id, r: {} });
        return;
      }
      if (m === "browser.open") r = { port: 8081 };
      if (m === "prefs.get") r = prefs;
      if (m === "prefs.set") { Object.assign(prefs, p); sessionStorage.setItem("prefs", JSON.stringify(prefs)); }
      if (p?.method === "WatchApplication") {
        map = id;
        const { instance, contexts } = p.request;
        active.set(id, p.method);
        const snapshot = () => {
          if (!active.has(id)) return;
          if (instance === "waiting") return;
          if (instance === "signals") return fixture.signals.snapshot();
          if (instance === "old") {
            active.delete(id);
            return send({ id, e: { code: "Unimplemented", message: "unknown method" } });
          }
          if (instance === "remote" && contexts.includes("staging")) return frame({
            ...empty(), nodes: [node("pod", { actions: ["logs"], shell: undefined })],
            groups: [{ id: "shop", kind: "kubernetes", name: "tools", where: "Staging" }],
          });
          frame(variants[instance] ?? { ...empty(), groups, nodes, edges });
        };
        if (fixture.delayWatch) {
          fixture.delayWatch = false;
          fixture.resumeWatch = snapshot;
          return;
        }
        return queueMicrotask(snapshot);
      }
      if (p?.method === "QueryApplicationTelemetry") {
        if (fixture.delayHistory && !p.request.traceId && p.request.kind === "traces") {
          fixture.delayHistory = false;
          fixture.resumeHistory = () => send({ id, r: fixture.signals.query(p.request) });
          return;
        }
        if (fixture.failTrace && p.request.traceId && p.request.kind === "traces") {
          fixture.failTrace = false;
          return queueMicrotask(() => send({ id, e: { code: "Unavailable", message: "Trace lookup interrupted" } }));
        }
        r = fixture.signals.query(p.request);
      }
      if (p?.method === "SetApplicationTelemetry") fixture.signals.turn(p.request.enabled);
      if (p?.method === "ApplicationLogs") {
        active.set(id, p.method);
        return queueMicrotask(() => lines(id, p.request.node, 100));
      }
      if (p?.method === "ApplicationForward") {
        active.set(id, p.method);
        return queueMicrotask(() => send({ id, ev: { port: 50001 } }));
      }
      if (p?.method === "ApplicationAction") {
        const { action, target, kind, product } = p.request;
        if (action === "start-file") frame({ ...empty(), groups, nodes, edges });
        else if (action === "forget") frame(empty());
        else if (action === "start-cluster") {
          clusterRequest = id;
          return frame({ sources: sources({ clusters: [{ ...cluster, starting: true, detail: "Waiting for nodes" }] }) });
        }
        else if (action === "set-kind") {
          Object.assign(indexer, { kind: kind ?? "worker", product, corrected: !!kind });
          frame({ nodes: [indexer] });
        }
        else {
          const n = target === indexer.id ? indexer : nodes.find((item) => item.id === target);
          n.status = action === "stop" ? "stopped" : "running";
          n.actions = action === "stop" ? ["start", "logs"] : ["stop", "restart", "logs", "shell"];
          frame({ nodes: [n] });
        }
      }
      queueMicrotask(() => send({ id, r }));
    }
  };
  window.fixture = {
    calls, prefs, frame, sources, connected, cluster,
    remote(gen) {
      push("conn", { state: "connected", gen, remote: true, ssh: true, endpoint: { key: "ssh:legacy", kind: "ssh" } });
      push("stateChanged", { state });
    },
    replaceApi() {
      nodes[0].actionToken = "new-api";
      frame({ nodes: [nodes[0]] });
    },
    rebuildBox() {
      rows.find((i) => i.name === "box").containerId = "rebuilt";
      Object.assign(nodes.find((n) => n.id === "worker"), { name: "new worker", status: "running", restarts: 0 });
      push("stateChanged", { state });
    },
    stopWaiting() {
      const next = structuredClone(state);
      next.fleets.shop.instances.find((i) => i.name === "waiting").status = "INSTANCE_STATUS_STOPPED";
      push("stateChanged", { state: next });
    },
    replaceIndexer() { indexer.actionToken = "replacement"; frame({ nodes: [indexer] }); },
    finishCluster(failed) {
      frame({ sources: sources({ clusters: failed ? [cluster] : [{ ...cluster, state: "on", detail: "", canStart: false }] }) });
      if (failed) send({ id: clusterRequest, e: { code: "FailedPrecondition", message: "Not enough memory password=qa-cluster-marker" } });
      else send({ id: clusterRequest, r: {} });
    },
    subscriptions: () => [...active.values()].sort(),
    visible: (visible) => listeners.forEach((fn) => fn({ visible })),
    stack() {
      for (const [id, method] of active) if (method === "ApplicationLogs") {
        const text = "Request failed" + "\n at process()".repeat(14) + "\n at finalProcess()";
        send({ id, ev: { dropped: 0, lines: [{ node: "api", time: String(Date.now() + ++nextLine), level: "error", text }] } });
      }
    },
    interruptLogs: () => {
      for (const [id, method] of active) if (method === "ApplicationLogs") {
        send({ id, ev: { dropped: 2, lines: [] } });
        active.delete(id);
        send({ id, e: { code: "FailedPrecondition", message: "Log read stopped password=qa-stream-marker" } });
      }
    },
    drop: () => { active.delete(map); send({ id: map, e: { code: "Unavailable", message: "test" } }); },
  };
})();
