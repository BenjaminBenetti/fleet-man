// Exercise the production panel over the same wire as the legacy-daemon tests.
// The fake observer advances only when a test changes the available evidence.
import assert from "node:assert/strict";

function signals(attributes) {
  const time = Date.now() - 2_000;
  const span = (id, node, parent, peer, start, duration, error) => ({
    id, node, parent, name: peer ? "call " + peer : "serve " + node,
    kind: peer ? "client" : "server", peer, start, duration, error, attributes: { "http.route": "/order" },
  });
  const traces = [
    { id: "a".repeat(32), name: "POST /order", time: String(time), duration: 1300, error: true,
      spans: [span("1", "web", "", "", 0, 1300), span("2", "web", "1", "api", 2, 1240),
        span("3", "api", "2", "", 10, 1230),
        // Put the failure below the fold, as in a multi-service checkout.
        ...Array.from({ length: 24 }, (_, i) => ({
          ...span("step-" + i, "api", "3", "", 11 + i / 4, 0.2), kind: "internal", name: "validate field " + i,
        })),
        { ...span("4", "api", "3", "db", 20, 1200, "write timed out"), attributes }] },
    { id: "b".repeat(32), name: "GET /cart", time: String(time + 1500), duration: 16, error: false,
      spans: [span("5", "api", "", "", 0, 16), span("6", "api", "5", "db", 4, 6)] },
  ];
  const lines = [
    { node: "api", time: String(time + 900), traceId: traces[0].id, text: "sending order password=qa-log-marker", level: "info" },
    { node: "web", time: String(time + 100), traceId: traces[0].id, text: "checkout", level: "info" },
  ];
  const single = { id: "c".repeat(32), name: "GET /health", time: String(time), duration: 2, error: false,
    spans: [span("7", "api", "", "", 0, 2)] };
  const peer = { id: "api-db", from: "api", to: "db", source: "sockets" };
  const measured = { source: "traces", rps: 12, p50: 6, p95: 1200, errors: 0.25 };
  const node = (id, kind = "service") => ({
    id, name: id, group: "shop", kind, status: "running", ports: [], published: [], actions: ["stop"],
  });
  const waiting = { telemetry: "none-seen", standIn: "collector:4317", waiting: true, hasTraces: false };
  let source = waiting, received;
  const snapshot = () => {
    const nodes = [node("web"), node("api"), node("db", "database"), node("collector", "collector")];
    if (received) nodes[1].telemetry = true;
    if (received === "calls") nodes[0].telemetry = true;
    fixture.frame({ snapshot: true, sources: fixture.sources(source), nodes, groups: [{ id: "shop", name: "shop", kind: "compose" }],
      edges: received === "calls" && source.telemetry !== "off" ? [
        { ...peer, ...measured }, { id: "web-api", from: "web", to: "api", ...measured, errors: 0 },
        { id: "output", from: "api", to: "collector", source: "sockets", plumbing: true },
      ] : [peer] });
  };
  fixture.signals = {
    snapshot,
    update(s, data) { source = s; received = data; snapshot(); },
    turn(enabled) {
      const on = received ? { ...waiting, telemetry: "receiving", waiting: false, hasTraces: true } : waiting;
      this.update(enabled ? on : { telemetry: "off", waiting: false, hasTraces: !!received }, received);
    },
    query(q) {
      const reply = { sources: fixture.sources(source), traces: [], lines: [], nextCursor: "" };
      if (!received) return reply;
      const of = (n) => !q.nodes?.length || q.nodes.includes(n);
      if (q.kind === "logs") {
        if (received === "calls") reply.lines = lines.filter((l) => of(l.node) && (!q.traceId || l.traceId === q.traceId));
      } else {
        const history = received === "single" ? [single] : traces;
        const matches = history.filter((t) => (!q.traceId || q.traceId === t.id) && (!q.errorsOnly || t.error)
          && (!q.text || t.name.toLowerCase().includes(q.text.toLowerCase()) || t.id.includes(q.text))
          && t.spans.some((s) => of(s.node) || of(s.peer)));
        if (!q.traceId) {
          const scope = history.filter((t) => t.spans.some((s) => of(s.node) || of(s.peer)));
          reply.totalTraces = scope.length;
          reply.failedTraces = scope.filter((t) => t.error).length;
          reply.matchingTraces = matches.length;
        }
        reply.traces = q.slowest ? matches : matches.reverse();
        // The older trace fills a whole page before its database step.
        // The list and the trace itself have independent cursors.
        if (q.nodes?.includes("db") && !q.cursor && matches.length === 2) {
          reply.traces = [traces[1]];
          reply.nextCursor = "older";
        } else if (q.cursor === "older" || (q.traceId === traces[0].id && matches.length)) {
          if (this.expired) return { ...reply, traces: [] };
          const last = q.cursor === "last-step";
          const spans = last ? traces[0].spans.slice(-1) : traces[0].spans.slice(0, -1);
          reply.traces = [{ ...traces[0], name: this.detailName ?? traces[0].name, spans, moreSpans: !last }];
          if (q.traceId && !last) reply.nextCursor = "last-step";
        }
      }
      return reply;
    },
  };
}

export async function checkTelemetry(p, { select, click, wait, key, active }) {
  const update = (s, received) => p.evaluate(([s, received]) => fixture.signals.update(s, received), [s, received]);
  const banner = (text) => p.locator(".av-banner").filter({ hasText: text }).waitFor();
  const queries = () => p.evaluate(() => fixture.calls.filter((v) => v.p?.method === "QueryApplicationTelemetry").length);
  const traces = ".av-p-whole[aria-label=Traces]", logs = ".av-p-whole[aria-label=Logs]";
  const view = (name) => click('.av-detail [role=radio]:has-text("' + name + '")');
  const title = (text) => p.locator(".av-detail h2").filter({ hasText: text }).waitFor();
  const panel = p.locator(".av-panel");
  const attributes = {
    "http.route": "/order", "url.full": "https://me:qa-url-marker@db/Order?id=42&token=AbC#part",
    "db.statement": "SELECT * FROM users WHERE password = 'qa-sql-marker' AND id = 123",
    password: "qa-span-marker",
  };
  await p.evaluate(signals, attributes);
  await select("signals");
  await banner(/Fleet is listening for telemetry.*Nothing has come yet/s);
  assert.equal(await p.locator(".av-dots i, .av-line.is-traces, .av-chip").count(), 0);
  assert.doesNotMatch(await panel.innerText(), /Collect telemetry/);
  assert.equal(await queries(), 0);
  await click(traces);
  await wait(".av-d-nothing:has-text('collector:4317')");
  await update({ telemetry: "none-seen", standIn: "collector:4317", waiting: false });
  await banner("Fleet is collecting telemetry");
  assert.doesNotMatch(await panel.innerText(), /Nothing has come yet|cached address/);
  await update({ telemetry: "receiving", standIn: "collector:4317" }, "calls");
  await banner("Fleet is collecting telemetry");
  await wait(".av-dots i");
  await wait(".av-d-trace");
  // Keep the map and its camera behind full-size details, without running
  // an animation for every dot the reader can't see.
  const motion = (moving, page = p) => page.waitForFunction((moving) => {
    const runs = document.querySelector(".av-dots")?.getAnimations({ subtree: true });
    return runs?.length && runs.every((a) => a.playState === (moving ? "running" : "paused"));
  }, moving);
  await motion(true);
  await click(".av-detail [data-tip='Use the whole panel']");
  await motion(false);
  await click(".av-detail [data-tip='Show the map again']");
  await motion(true);
  await p.emulateMedia({ reducedMotion: "reduce" });
  await p.locator(".av-dots").waitFor({ state: "detached" });
  await p.emulateMedia({ reducedMotion: "no-preference" });
  await motion(true);
  // Moving the existing element between documents cancels Web Animations.
  await p.locator(".tab[data-tip=Application]").click({ button: "right" });
  const popup = p.waitForEvent("popup");
  await click(".menu :text('Move to a window')");
  const q = await popup;
  await q.setViewportSize({ width: 1280, height: 800 });
  await motion(true, q);
  await q.emulateMedia({ reducedMotion: "reduce" });
  await q.locator(".av-dots").waitFor({ state: "detached" });
  await q.emulateMedia({ reducedMotion: "no-preference" });
  await motion(true, q);
  await q.locator(".av-tools [role=radio]").filter({ hasText: "Flat" }).click();
  await q.locator("[data-tip='Back to the main window']").click();
  await wait(".av-stage.is-flat:not(.is-turning)");
  await motion(true);
  await click(".av-tools [role=radio]:has-text('3D')");
  await wait(".av-stage:not(.is-flat):not(.is-turning)");
  await update({ telemetry: "receiving", sampled: true, missed: true, telemetryDetail: "A gap password=qa-gap-marker" }, "calls");
  await banner(/missed.*sampled.*gap/s);
  assert.match(await panel.innerText(), /A gap password=qa-gap-marker/);
  await update({ telemetry: "receiving" }, "calls");
  await p.locator(".av-banner").waitFor({ state: "detached" });
  await title("Traces of the application");
  assert.equal(await p.getAttribute(traces, "aria-pressed"), "true");
  const rows = p.locator(".av-d-trace");
  assert.match(await rows.first().innerText(), /GET/);
  await view("Slowest");
  await rows.first().filter({ hasText: "POST" }).waitFor();
  await view("Failed");
  await p.waitForFunction(() => document.querySelectorAll(".av-d-trace").length === 1);
  assert.equal(await p.locator(".av-d-traces .av-d-tally").innerText(), "1 of 2 traces");
  const filter = p.locator('[aria-label="Filter by name or id"]');
  await filter.fill("nothing");
  await wait(".av-d-nothing:has-text('No trace matches')");
  assert.equal(await p.locator(".av-d-traces .av-d-tally").innerText(), "0 of 2 traces");
  assert.equal(await p.locator(".av-d-traces .av-d-count").textContent(), "1");
  await click(".av-d-nothing button");
  // The list already has a waterfall. An interrupted lookup must not make
  // that copy appear current or leave the user without a way to retry.
  await p.evaluate(() => { fixture.failTrace = true; });
  await click(".av-d-trace.is-failed");
  await wait(".av-d-why:has-text('write timed out')");
  const interrupted = p.locator(".av-detail [role=alert]").filter({ hasText: "Trace lookup interrupted" });
  await interrupted.getByRole("button", { name: "Try again" }).click();
  await interrupted.waitFor({ state: "detached" });
  await wait(".av-d-why:has-text('write timed out')");
  await p.waitForFunction(() => {
    const row = document.querySelector(".av-d-span.is-cause")?.getBoundingClientRect();
    const list = document.querySelector(".av-d-fall .av-d-list")?.getBoundingClientRect();
    return row && list && row.top >= list.top && row.bottom <= list.bottom;
  });
  await wait(".av-chip.is-failing:visible");
  assert.equal(await p.locator(".av-chip.is-failing:visible").count(), 1);
  await click(".av-d-why button");
  await wait(".av-d-span-detail:has-text('/order')");
  for (const [name, value] of Object.entries(attributes)) {
    const entry = p.locator(".av-d-attributes > div").filter({ has: p.getByText(name, { exact: true }) });
    assert.equal(await entry.locator("dd").textContent(), value);
    await entry.locator("button").click();
    assert.equal(await p.evaluate(() => fixture.copied), value);
  }
  await key("Escape");
  await p.locator(".av-d-span-detail").waitFor({ state: "detached" });
  await click("[data-tip='The map shows the way of this trace']");
  await wait("[data-tip='Show the way of this trace on the map']");
  await view("Logs");
  await wait(".av-d-line:has-text('sending order password=qa-log-marker')");
  await key("Escape");
  await title("Traces of the application");
  await key("Escape");

  // SDK-only services have no ApplicationLogs stream. A trace link still
  // works from the global log, through both keyboard and mouse navigation.
  await click(logs);
  await wait(".av-d-line-trace");
  await active("WatchApplication");
  await p.locator(".av-d-log").focus();
  await key("ArrowDown");
  await key("Enter");
  // A toast from the previous action can still cover this log-line menu.
  // Exercise the overlap even when CI timing has let that toast expire.
  const message = await p.addStyleTag({ content: ".toasts { inset: 0; width: auto; pointer-events: auto; }" });
  await click(".menu :text('Open its trace')");
  await message.evaluate((el) => el.remove());
  await title("POST /order");
  await key("Escape");
  await title("Logs of all containers");
  await click(".av-d-line-trace");
  await click(".av-d-span");
  await wait(".av-d-span-detail");
  await key("Escape");
  await key("Escape");
  await title("Logs of all containers");
  await key("Escape");
  await click('[data-label="api"] .av-name');
  await wait(".av-d-node:has-text('Called by')");
  assert.match(await p.locator(".av-d-node").innerText(), /Calls to it[\s\S]*12/);
  await click(".av-detail [aria-label=Stop]");
  assert.match(await p.locator("[role=dialog]").innerText(), /web calls it/);
  await key("Escape");
  await click(".av-d-line-row:has-text('db')");
  await wait(".av-d-call");
  assert.match(await p.locator(".av-d-edge").innerText(), /25%[\s\S]*p50[\s\S]*p95/);
  assert.equal(await p.locator(".av-d-call").count(), 1);
  await click(".av-d-edge button:has-text('Load more')");
  await wait(".av-d-call.is-failed:has-text('write timed out')");
  assert.equal(await p.locator(".av-d-call").count(), 2);
  await click(".av-d-call.is-failed");
  await wait(".av-d-span-detail");
  await key("Escape");
  await p.locator(".av-d-span-detail").waitFor({ state: "detached" });
  await key("Escape");
  await wait(".av-d-call.is-failed:focus");
  assert.equal(await p.locator(".av-d-call").count(), 2);
  await click(".av-detail [data-tip=Close]");

  const count = await p.locator(".av-hit").count();
  await click("[data-tip='What the map shows']");
  await click(".menu :text('Show connections that carry telemetry')");
  await p.waitForFunction((n) => document.querySelectorAll(".av-hit").length === n + 1, count);
  await click("[data-tip='What the map shows']");
  await click(".menu :text('Collect it from this instance')");
  await banner("Telemetry is off");
  assert.equal(await p.locator(".av-dots i, .av-line.is-traces").count(), 0);
  await wait(".av-line.is-sockets");
  await click(traces);
  await wait(".av-d-trace.is-failed");
  await p.evaluate(() => { fixture.signals.detailName = "Confirmed checkout"; });
  await click(".av-d-trace.is-failed");
  await title("Confirmed checkout");
  // After eviction, keep the last full answer, including any late root.
  await p.evaluate(() => { fixture.signals.expired = true; fixture.visible(false); });
  await active();
  await p.evaluate(() => fixture.visible(true));
  await wait(".av-d-facts:has-text('no longer kept')");
  assert.equal(await p.locator(".av-detail h2").innerText(), "Confirmed checkout");
  await wait(".av-d-why:has-text('write timed out')");
  await view("Logs");
  await wait(".av-d-line:has-text('sending order password=qa-log-marker')");
  await key("Escape");
  await key("Escape");
  await click(".av-banner button:has-text('Turn on')");
  await banner("Fleet is collecting telemetry");
  // A fresh instance with no history yet still offers Turn on in Traces.
  await update({ telemetry: "none-seen", waiting: true, hasTraces: false, standIn: "collector:4317" });
  await click(".av-banner button:has-text('Turn off')");
  await banner("Telemetry is off");
  await click(traces);
  await click(".av-d-nothing button:has-text('Turn on')");
  await banner("Fleet is listening");
  assert.deepEqual(await p.evaluate(() => fixture.calls.filter((v) => v.p?.method === "SetApplicationTelemetry")
    .map((v) => v.p.request.enabled)), [false, true, false, true]);
  for (const [telemetry, title, detail] of [
    ["encrypted", "Telemetry is encrypted", "No traces to read"],
    ["nothing-listening", "nothing listens", "Start a collector"],
    ["none-seen", "No telemetry seen", "None have arrived"],
    ["receiving", "No traces yet", "receiving telemetry"],
  ]) {
    await update({ telemetry });
    await banner(title);
    await p.locator(".av-d-nothing").filter({ hasText: detail }).waitFor();
  }
  // The first trace need not involve another service. There is still just
  // an open socket, but the empty-state notice must go away.
  const target = "http://me:qa-export-marker@missing:4318/Logs?token=AbC#part";
  await update({ telemetry: "nothing-listening", unservedTarget: target });
  await banner(target);
  await p.locator(".av-d-nothing").filter({ hasText: target }).waitFor();
  const probes = () => p.evaluate(() => fixture.calls.filter((v) => v.p?.method === "QueryApplicationTelemetry" && v.p.request.limit === 1).length);
  const old = await probes();
  await update({ telemetry: "receiving", hasTraces: true }, "single");
  await wait(".av-d-trace:has-text('GET /health')");
  await p.locator(".av-banner").waitFor({ state: "detached" });
  assert.equal(await probes(), old);
  assert.equal(await p.locator(".av-dots i, .av-line.is-traces, .av-chip").count(), 0);
  await update({ telemetry: "receiving" }, "calls");
  await wait(".av-d-trace.is-failed");
  await p.evaluate(() => fixture.visible(false));
  await active();
  const before = await queries();
  await p.waitForTimeout(2200);
  assert.equal(await queries(), before);
  await p.evaluate(() => { fixture.delayHistory = true; fixture.visible(true); });
  await active("WatchApplication");
  await wait(".av-d-traces [role=status]:has-text('Refreshing')");
  await p.evaluate(() => fixture.resumeHistory());
  await p.locator(".av-d-traces [role=status]").waitFor({ state: "detached" });
  await wait(".av-d-trace");
  await select("box");
  await wait('[data-label="db"] .av-name');
  assert.equal(await p.locator(traces).count(), 0);
  await select("signals");
  await wait(".av-d-trace");
}
