// Synthetic WebSocket and Electron host for Fleet's unmodified production renderer.
(() => {
  const id = "0123456789abcdeffedcba98", fleet = "fixture", instance = "wf-" + id, workflow = "Patch review", containerId = "fixture-container";
  const stage = "review", session = instance + "~review-2", pane = "%9", questionId = "aabb00112233445566778899aabbccdd";
  const target = { instance, session, pane, containerId };
  const request = { fleet, runId: id, stage, round: 2, questionId };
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
  const runtime = { fleet, instance, sessions: [session, instance + "~verify-2", instance + "~manual"].map(name => ({name, windows: 1, attached: false, shipPrUrl: ""})), forwardedPorts: [], agentTool: "AGENT_TOOL_CLAUDE", agentActivity: "AGENT_ACTIVITY_WORKING" };
  const state = { fleets: { [fleet]: { name: fleet, remote: "file:///fixtures/patch-review", instances: [
    { name: instance, displayName: "Review workspace", status: "INSTANCE_STATUS_RUNNING", containerId, backend: "BACKEND_TYPE_DEVCONTAINER", automated: true, warnings: [], workflowRun: id, branch: "review" },
  ], settings: { workflows: [], agents: [], triggers: [], layoutPresets: [], claudeCodeMount: true } } }, groupLayouts: {} };
  let active = false;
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
      if (m === "rpc" && p.method === "ListWorkflowRuns") value = { runs: [{ runId: id, fleet, workflow, status: "running", started: run.started, stages: ["review", "verify"], notifications: notices.length, waitingForUser: active }] };
      if (m === "rpc" && p.method === "ResolveWorkflowQuestion") {
        resolves.push(p.request);
        value = active && Object.keys(request).every(k => p.request[k] === request[k]) ? target : {};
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
  window.fixture = { attaches, resolves, desktop, prefs, request, target, problems, publish,
    ask() {
      active = true;
      const at = new Date().toISOString(), message = "Claude is waiting for user input";
      run.visits[2].questions = [{ id: questionId, pane }];
      run.visits[2].question_container_id = containerId;
      run.notifications.push({ stage, round: 2, question_id: questionId, at, message });
      notices.push({ ...request, id: id + "/review/2/question/" + questionId, workflow, at, message });
      runtime.agentActivity = "AGENT_ACTIVITY_WAITING_FOR_USER";
      publish();
    },
    answer() {
      active = false;
      delete run.visits[2].questions;
      delete run.visits[2].question_container_id;
      runtime.agentActivity = "AGENT_ACTIVITY_WORKING";
      publish();
    }
  };
})();
