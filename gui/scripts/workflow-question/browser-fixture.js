// Synthetic WebSocket and Electron host for Fleet's unmodified production renderer.
(() => {
  const id = "0123456789abcdeffedcba98", fleet = "fixture", instance = "wf-" + id, workflow = "Patch review", containerId = "fixture-container";
  const rawId = "aabb00112233445566778899aabbccdd";
  // Both sources use the same opaque id and share an instance. The second
  // source exists only in this fixture and has no public agent-tool enum.
  const episode = (source, stage, pane, visit, tool) => ({
    request: { fleet, runId: id, stage, round: 2, questionId: source + ":" + rawId },
    target: { instance, session: instance + "~" + stage + "-2", pane, containerId },
    visit, tool,
  });
  const episodes = {
    claude: episode("claude", "review", "%9", 2, "AGENT_TOOL_CLAUDE"),
    fixture: episode("fixture", "verify", "%12", 3, "AGENT_TOOL_UNSPECIFIED"),
  };
  const stageVisit = (name, round, status) => ({ stage: name, round, status, instance, agent: "reviewer", session: name + "-" + round });
  const run = {
    id, fleet, workflow, status: "running", round: 2, started: new Date(Date.now() - 420000).toISOString(), shared_instance: true,
    definition: { name: workflow, entry_stage: "prepare", stages: {
      prepare: { agent: "reviewer" }, review: { agent: "reviewer", inputs: { plan: "stages.prepare.output" } },
      verify: { agent: "reviewer", inputs: { plan: "stages.prepare.output" } },
    } },
    current: { prepare: 0, review: 2, verify: 3 },
    visits: [stageVisit("prepare", 1, "succeeded"), stageVisit("review", 1, "succeeded"), stageVisit("review", 2, "running"), stageVisit("verify", 2, "running")],
    notifications: []
  };
  const runtime = { fleet, instance, sessions: [episodes.claude.target.session, episodes.fixture.target.session, instance + "~manual"].map(name => ({name, windows: 1, attached: false, shipPrUrl: ""})), forwardedPorts: [], agentTool: "AGENT_TOOL_CLAUDE", agentActivity: "AGENT_ACTIVITY_WORKING" };
  const state = { fleets: { [fleet]: { name: fleet, remote: "file:///fixtures/patch-review", instances: [
    { name: instance, displayName: "Review workspace", status: "INSTANCE_STATUS_RUNNING", containerId, backend: "BACKEND_TYPE_DEVCONTAINER", automated: true, warnings: [], workflowRun: id, branch: "review" },
  ], settings: { workflows: [], agents: [], triggers: [], layoutPresets: [], claudeCodeMount: true } } }, groupLayouts: {} };
  let active;
  const notices = [], desktop = [], attaches = [], resolves = [], problems = [], prefs = { welcomed: true, termWebgl: false };
  let ws;
  const frame = (f) => ws.onmessage({ data: JSON.stringify(f) });
  const push = (kind, data) => frame({ push: kind, d: data });
  const publish = () => {
    push("workflowNotifications", { notifications: notices });
    push("runtimeChanged", { runtime: [runtime] });
  };
  window.fleetHost = new Proxy({
    init: { platform: "linux", nativeFrame: true, home: "/fixtures", electron: "fixture", ws: "ws://fixture.invalid" },
    onWindowState: () => () => {}
  }, { get: (o, k) => k in o ? o[k] : async () => undefined });
  window.Notification = class { constructor(title, options) { Object.assign(this, { title, options }); desktop.push(this); } };
  window.WebSocket = class {
    constructor() {
      ws = this;
      setTimeout(() => {
        this.onopen();
        push("ready", {});
        push("conn", { state: "connected", gen: 1, remote: false, ssh: false, gateway: false, endpoint: { key: "local", kind: "local" } });
        push("stateChanged", { state });
        publish();
      }, 30);
    }
    send(raw) {
      if (typeof raw !== "string") return;
      const { id: call, m, p } = JSON.parse(raw);
      if (!m) return;
      let value = {};
      if (m === "app.info") value = { hostname: "fixture", platform: "linux", version: "fixture", firstRun: false, hasGh: false };
      if (m === "app.log") problems.push(p.message);
      if (m === "prefs.get") value = prefs;
      if (m === "prefs.set") Object.assign(prefs, p);
      if (m === "workflow.run") {
        if (p.fleet !== fleet || p.runId !== id) throw Error("Unexpected requested run");
        value = { run: JSON.stringify(run) };
      }
      if (m === "rpc" && p.method === "ListWorkflowRuns") value = { runs: [{ runId: id, fleet, workflow, status: "running", started: run.started, stages: ["review", "verify"], notifications: notices.length, waitingForUser: !!active }] };
      if (m === "rpc" && p.method === "ResolveWorkflowQuestion") {
        resolves.push(p.request);
        value = active && Object.entries(active.request).every(([k,v]) => p.request[k] === v) ? active.target : {};
      }
      if (m === "pty.attach") {
        attaches.push(p);
        queueMicrotask(() => {
          const bytes = new TextEncoder().encode("Synthetic terminal fixture\r\n");
          const packet = new Uint8Array(4 + bytes.length);
          new DataView(packet.buffer).setUint32(0, call);
          packet.set(bytes, 4);
          ws.onmessage({data: packet.buffer});
        });
        return;
      }
      queueMicrotask(() => frame({ id: call, r: value }));
    }
  };
  window.fixture = { attaches, resolves, desktop, prefs, episodes, problems, publish,
    diagnostics: () => ({
      marks: [...document.querySelectorAll('[aria-label="Waiting for user"]')].slice(0, 10).map(el => el.outerHTML.slice(0, 300)),
      attaches: attaches.length, resolves: resolves.length, notes: desktop.length, errors: problems.slice(0, 6).map(s => s.slice(0, 600)),
    }),
    ask(source = "claude") {
      active = episodes[source];
      const { request, target, visit, tool } = active;
      const { stage, questionId, round } = request;
      const at = new Date().toISOString(), message = "Waiting for user input";
      run.visits[visit].questions = [{ id: questionId, pane: target.pane }];
      run.visits[visit].question_container_id = containerId;
      run.notifications.push({ stage, round: 2, question_id: questionId, at, message });
      notices.unshift({ ...request, id: [id, stage, round, "question", questionId].join("/"), workflow, at, message });
      runtime.agentTool = tool;
      runtime.agentActivity = "AGENT_ACTIVITY_WAITING_FOR_USER";
      publish();
    },
    answer() {
      delete run.visits[active.visit].questions;
      delete run.visits[active.visit].question_container_id;
      active = undefined;
      runtime.agentTool = "AGENT_TOOL_CLAUDE";
      runtime.agentActivity = "AGENT_ACTIVITY_WORKING";
      publish();
    }
  };
})();
