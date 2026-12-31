// Browser checks for the built renderer. Run after npm run build, with
// Playwright and Chromium installed separately (no Electron or Docker needed).
// node scripts/application/check.mjs [absolute path to the playwright module]
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { checkTelemetry } from "./telemetry.mjs";

const { chromium } = createRequire(import.meta.url)(process.argv[2] || "playwright");
const b = await chromium.launch({ args: ["--disable-dev-shm-usage"] });
const c = await b.newContext({ viewport: { width: 1280, height: 800 } });
c.setDefaultTimeout(5000);
const errors = [];
c.on("page", (p) => p.on("pageerror", (e) => errors.push(e.message)));
const base = new URL("../../dist/renderer/", import.meta.url);
await c.addInitScript({ path: fileURLToPath(new URL("daemon.js", import.meta.url)) });
await c.route("**/*", async (r) => {
  const u = new URL(r.request().url());
  if (u.origin !== "http://localhost") { errors.push(u.origin); return r.abort(); }
  const path = u.pathname === "/" ? "index.html" : u.pathname.slice(1);
  // Vite keeps the extra dot in first.worker-<hash>.js.
  if (!/^(?:[\w-]+\/)*[\w-]+(?:\.[\w-]+)+$/.test(path)) return r.fulfill({ status: 404 });
  return r.fulfill({ path: fileURLToPath(new URL(path, base)) });
});
const p = await c.newPage();
const wait = (selector) => p.locator(selector).first().waitFor();
const click = (selector) => p.locator(selector).first().click();
const key = (k) => p.keyboard.press(k);
const select = async (name) => {
  await click(".av-p-at");
  await p.locator(".av-p-choice").filter({ hasText: new RegExp("^" + name + "$") }).click();
  await p.locator(".av-p-at").filter({ hasText: name }).waitFor();
};
const active = (...methods) => p.waitForFunction((m) => fixture.subscriptions().join() === m.join(), methods.sort());
const body = () => p.locator(".av-panel").innerText();
const legacy = async () => assert.doesNotMatch(await body(), /telemetry|traces/i);
const label = (id) => '[data-label="' + id + '"] .av-name';
const mutations = () => p.evaluate(() => fixture.calls.filter((c) => c.p?.method === "ApplicationAction").map((c) => c.p.request));
const sameMap = async () => {
  await wait(".av-block");
  assert.equal(await p.locator(".av-block").count(), 6);
  assert.equal(await p.locator(".av-hit").count(), 1);
};
try {
  await readFile(new URL("index.html", base));
  await p.goto("http://localhost/");
  await wait(".tab");
  await key("Control+Shift+P");
  await p.keyboard.type("Application");
  await key("Enter");
  await wait(".av-state");
  assert.match(await body(), /No instance chosen/);
  await p.locator(".tab[data-tip=Application]").dblclick();
  await select("box");
  await sameMap();
  await active("WatchApplication");
  await legacy();
  // A split next to Inspector can leave just enough room for the counts
  // and too little for Find, especially with a remote context picker.
  await p.evaluate(() => fixture.frame({
    nodes: [{ id: "loading", name: "loading", group: "shop", status: "starting", kind: "service", ports: [], published: [], actions: [] }],
    sources: fixture.sources({ clusters: [{ name: "QA", context: "qa", state: "remote", detail: "" }] }),
  }));
  await wait("[data-tip='Remote Kubernetes contexts']");
  const overlaps = await p.locator(".av-panel").evaluate((panel) => {
    const header = panel.querySelector(".av-p-head");
    const original = panel.style.width;
    const bad = [260, 288, 320, 480, 641, 650, 760, 830, 900, 1200, 1280].filter((width) => {
      panel.style.width = width + "px";
      const counts = header.querySelector(".av-p-counts").getBoundingClientRect();
      const find = header.querySelector(".av-find").getBoundingClientRect();
      return header.scrollWidth > header.clientWidth + 1 || (counts.bottom > find.top && counts.right > find.left);
    });
    panel.style.width = original;
    return bad;
  });
  assert.deepEqual(overlaps, []);
  // A dismissed notice stays out of the way until its cause comes back.
  const shared = (n) => p.evaluate((count) => fixture.frame({
    sources: fixture.sources({ engine: "shared", otherContainers: count, finishedContainers: 1 }),
  }), n);
  await p.evaluate(() => fixture.frame({ removedNodes: ["loading"] }));
  await p.locator(label("loading")).waitFor({ state: "detached" });
  await shared(3);
  const sharedNotice = p.locator(".av-banner").filter({ hasText: "Shared Docker engine" });
  await sharedNotice.locator("[data-tip='Hide this']").click();
  await sharedNotice.waitFor({ state: "detached" });
  await shared(4);
  await p.locator(".av-banner").filter({ hasText: "Finished containers" }).waitFor();
  assert.equal(await sharedNotice.count(), 0);
  await p.evaluate(() => fixture.frame({ sources: fixture.sources() }));
  await p.locator(".av-banner").waitFor({ state: "detached" });
  await shared(1);
  await sharedNotice.filter({ hasText: "1 container is hidden" }).waitFor();
  await p.evaluate(() => fixture.frame({ sources: fixture.sources() }));
  await p.locator(".av-banner").waitFor({ state: "detached" });
  await sameMap();
  await click(label("api"));
  await active("ApplicationLogs", "WatchApplication");
  await wait(".av-d-acts");
  await legacy();
  assert.ok((await p.locator(".av-d-why").innerText()).includes("health check failing: GET /healthz returned 503 password=qa-health-marker"));
  assert.match(await p.locator(".av-d-details").innerText(), /Unhealthy for\s+6 min/);
  assert.match(await p.locator(".av-d-details").innerText(), /shop \(compose.yaml\)/);
  assert.equal(await p.getByText("Open in browser", { exact: true }).count(), 1);
  await p.getByText("Open in browser", { exact: true }).click();
  await p.waitForFunction(() => fixture.calls.some((c) => c.m === "browser.open"));
  const browser = await p.evaluate(() => fixture.calls.find((c) => c.m === "browser.open").p);
  assert.equal(browser.targetPort, 8080);
  assert.equal(browser.instance, "box");
  assert.deepEqual(browser.target, { gen: 1, containerId: "box-id" });
  await click(".av-d-ports button:has-text('Forward')");
  await active("ApplicationForward", "ApplicationLogs", "WatchApplication");
  await p.waitForFunction(() => fixture.calls.some((c) => c.m === "browser.open" && c.p.targetPort === 50001 && c.p.forwardedFrom === 80));
  const request = await p.evaluate(() => fixture.calls.find((c) => c.p?.method === "ApplicationForward").p.request);
  assert.deepEqual([request.node, request.port, request.actionToken], ["api", 80, "api-version"]);
  assert.match(await p.locator(".av-d-ports").innerText(), /localhost:50001/);
  await click("[data-tip='Stop forwarding port 80']");
  await active("ApplicationLogs", "WatchApplication");
  await wait(".av-d-ports button:has-text('Forward')");
  // Planning a profile switch can outlive the workload that published a port.
  await p.evaluate(() => { fixture.delayBrowser = true; });
  await p.getByText("Open in browser", { exact: true }).click();
  await p.evaluate(async () => {
    fixture.replaceApi();
    fixture.finishBrowser();
    await new Promise(requestAnimationFrame);
  });
  assert.equal(await p.evaluate(() => fixture.calls.filter((c) => c.m === "browser.open").length), 2);
  await click(".av-detail [role=radio]:has-text('Logs')");
  await wait(".av-d-line");
  await legacy();
  await p.locator("[aria-label='Search the log']").fill("password=qa-log-marker");
  await wait(".av-d-line mark:has-text('password=qa-log-marker')");
  await p.locator("[aria-label='Search the log']").fill("line 8");
  await key("Escape");
  assert.equal(await p.locator("[aria-label='Search the log']").inputValue(), "");
  await click(".av-d-tools [role=radio]:has-text('Errors')");
  assert.match(await p.locator(".av-d-tally").innerText(), /20 of 100/);
  await p.locator("[aria-label='Search the log']").fill("missing message");
  await wait(".av-d-nothing:has-text('No line matches')");
  await click(".av-d-nothing button:has-text('Show every line')");
  await wait(".av-d-line");
  await p.evaluate(() => fixture.stack());
  const searchLog = p.locator("[aria-label='Search the log']");
  await searchLog.fill(" finalProcess ");
  const hit = p.locator(".av-d-line .is-cut mark").filter({ hasText: "finalProcess" });
  await hit.waitFor({ state: "attached" });
  assert.ok(await hit.evaluate((el) => el.getBoundingClientRect().bottom <= el.closest(".is-cut").getBoundingClientRect().bottom));
  await searchLog.fill("Request failed");
  await click(".av-d-line button:has-text('Show all 16 rows')");
  await searchLog.fill("line 8");
  await p.locator(".av-d-line:has-text('Request failed')").waitFor({ state: "detached" });
  await searchLog.fill("Request failed");
  await wait(".av-d-line:has-text('Request failed')");
  assert.equal(await p.locator(".av-d-line .is-cut").count(), 0);
  await searchLog.fill("");
  await p.evaluate(() => fixture.interruptLogs());
  await wait(".av-d-log-warning:has-text('2 lines skipped')");
  await wait(".av-d-log-warning:has-text('Log read stopped password=qa-stream-marker')");
  await active("WatchApplication");
  await legacy();
  await click(".av-d-log-warning button");
  await active("ApplicationLogs", "WatchApplication");
  await p.locator(".av-d-log-warning").first().waitFor({ state: "detached" });
  await click(".av-d-scope button.is-add");
  await click(".menu :text-is('All containers')");
  await active(...Array(5).fill("ApplicationLogs"), "WatchApplication");
  await click(".av-d-scope button");
  await click(".menu :text-is('Only api')");
  await active("ApplicationLogs", "WatchApplication");
  await p.evaluate(() => fixture.visible(false));
  await active();
  await p.evaluate(() => { fixture.delayWatch = true; fixture.visible(true); });
  await active("WatchApplication");
  await wait(".av-map.is-stale");
  assert.match(await p.locator(".av-banner[role=status]").allTextContents().then((s) => s.join(" ")), /Refreshing/);
  assert.equal(await p.locator(".av-d-acts").count(), 0);
  await p.evaluate(() => fixture.resumeWatch());
  await active("ApplicationLogs", "WatchApplication");
  await p.locator(".av-map.is-stale").waitFor({ state: "detached" });
  // The first batch of log lines can follow the fresh map.
  await p.locator(".av-detail [role=status]").filter({ hasText: "Refreshing logs" }).waitFor({ state: "detached" });
  assert.doesNotMatch(await body(), /Refreshing/);
  await p.evaluate(() => fixture.frame({ sources: fixture.sources({ helper: "failed", detail: "stopped" }) }));
  await wait(".av-map.is-stale");
  await active("WatchApplication");
  assert.equal(await p.locator(".av-d-acts, .av-banner [data-tip='Hide this']").count(), 0);
  await click(".av-banner button");
  await active("ApplicationLogs", "WatchApplication");
  await wait(".av-d-line");
  await p.evaluate(() => fixture.frame({ removedNodes: ["api"] }));
  await active("WatchApplication");
  await wait(".av-d-end");
  assert.match(await body(), /Removed/);
  assert.equal(await p.locator(".av-d-acts").count(), 0);
  await click(".av-detail [data-tip=Close]");
  await p.evaluate(() => fixture.drop());
  await wait(".av-map.is-stale");
  assert.match(await body(), /connection to Fleet is lost/);
  await click(".av-banner button");
  await sameMap();
  await click(label("db"));
  await click(".av-detail [aria-label=Stop]");
  await wait("[role=dialog]");
  assert.match(await p.locator("[role=dialog]").innerText(), /api depends/);
  await key("Escape");
  assert.deepEqual(await mutations(), []);
  await click(".av-detail [aria-label=Stop]");
  await click("[role=dialog] button:has-text('Stop')");
  await wait(".av-detail [aria-label=Start]");
  await click(".av-detail [aria-label=Start]");
  await wait(".av-detail [aria-label=Stop]");
  assert.deepEqual((await mutations()).map((m) => m.action), ["stop", "start"]);
  await click(".av-detail [data-tip=Close]");
  await p.locator(label("db")).focus();
  await key("l");
  await wait(".av-d-ends");
  assert.match(await body(), /Compose dependency/);
  await key("Escape");
  await p.locator(label("api")).focus();
  await key("c");
  await p.waitForFunction(() => document.querySelectorAll(".av-block").length === 1);
  await select("worker");
  await wait(label("other"));
  await select("box");
  await p.waitForFunction(() => document.querySelectorAll(".av-block").length === 1);
  await p.waitForFunction(() => Object.values(fixture.prefs.applicationMaps || {}).some((m) => m.collapsed.includes("shop")));
  await click(".tab:has-text('Dashboard')");
  await active();
  await p.waitForTimeout(600);
  await p.reload();
  await wait(".tab[data-tip=Application]");
  await active();
  await click(".tab[data-tip=Application]");
  await wait(".av-block");
  assert.equal(await p.locator(".av-block").count(), 1);
  await click(".av-name");
  await p.waitForFunction(() => document.querySelectorAll(".av-block").length === 6);
  await click(".av-p-whole");
  await wait(".av-d-line");
  await active(...Array(5).fill("ApplicationLogs"), "WatchApplication");
  await click(".av-detail [data-tip='Use the whole panel']");
  await p.locator(".av-beside [inert]").waitFor({ state: "attached" });
  await click(".av-detail [data-tip='Show the map again']");
  await click(".av-detail [data-tip=Close]");
  await active("WatchApplication");
  // A failed worker falls back to a synchronous layout. Check that a
  // wide project actually receives the worker's result and releases it.
  await select("waiting");
  await p.locator(".av-state").filter({ hasText: "Getting ready" }).waitFor();
  await active("WatchApplication");
  await p.evaluate(() => {
    const Worker = window.Worker;
    window.Worker = class extends Worker {
      constructor(...args) {
        super(...args);
        window.Worker = Worker;
        this.addEventListener("message", () => { fixture.laidOut = true; });
      }
      terminate() { fixture.terminated = true; super.terminate(); }
    };
    const groups = ["a", "b"].map((id) => ({ id, name: id, kind: "compose" }));
    const nodes = Array.from({ length: 12 }, (_, i) => ({
      id: "job" + i, name: "job" + i, kind: "service", group: groups[i % 2].id, status: "running",
      ports: [], published: [], actions: [],
    }));
    fixture.frame({ snapshot: true, groups, nodes, sources: fixture.sources() });
  });
  await wait(".av-block");
  assert.ok(await p.evaluate(() => fixture.laidOut && fixture.terminated));
  await select("box");
  await sameMap();
  // An instance can stop before its pending map request ever completes.
  await select("waiting");
  await p.locator(".av-state").filter({ hasText: "Getting ready" }).waitFor();
  await active("WatchApplication");
  await p.evaluate(() => fixture.stopWaiting());
  await p.locator(".av-state").filter({ hasText: "waiting is stopped" }).waitFor();
  await active();
  assert.ok(await p.locator(".av-state").getByRole("button", { name: "Start", exact: true }).isEnabled());
  for (const [name, message] of [
    ["stopped", "is stopped"], ["starting", "is starting"], ["rebuild", "being rebuilt"], ["failed", "failed"],
    ["new", "Getting ready"], ["empty", "No applications found"], ["denied", "Container access denied"],
    ["cluster", "cluster mini is off"], ["gone", "helper did not start"], ["old", "does not support"],
    ["files", "found in the workspace"],
  ]) {
    await select(name);
    await p.locator(".av-state").filter({ hasText: message }).waitFor();
    await legacy();
    if (name === "gone") assert.match(await body(), /No space left password=qa-helper-marker/);
  }
  assert.equal(await p.locator(".av-files button:has-text('Start')").count(), 1);
  await click(".av-files button:has-text('Start')");
  await sameMap();
  assert.equal((await mutations()).at(-1).target, "compose.yaml");
  await select("cluster");
  await click(".av-state button:has-text('Start mini')");
  await p.locator(".av-state").filter({ hasText: "Waiting for nodes" }).waitFor();
  assert.equal((await mutations()).at(-1).target, "mini");
  assert.equal((await mutations()).at(-1).actionToken, "local");
  await p.evaluate(() => fixture.finishCluster(true));
  await p.getByText(/Not enough memory password=qa-cluster-marker/).first().waitFor();
  await legacy();
  await wait(".av-state button:has-text('Start mini')");
  await select("kube");
  await wait(label("indexer"));
  await p.evaluate(() => fixture.frame({ sources: fixture.sources({ clusters: [fixture.cluster] }) }));
  await click(".av-banner button:has-text('Start mini')");
  await p.locator(".av-banner").filter({ hasText: "Waiting for nodes" }).waitFor();
  await p.evaluate(() => fixture.finishCluster(false));
  await p.locator(".av-banner").waitFor({ state: "detached" });
  await click(label("indexer"));
  await wait(".av-detail [aria-label=Restart]");
  assert.ok(await p.locator(".av-detail [aria-label=Shell]").isDisabled());
  assert.match(await p.locator(".av-d-title").innerText(), /Worker in search/);
  assert.match(await p.locator(".av-d-why").innerText(), /out of memory at 512 MiB, restarted 12 times/);
  assert.match(await p.locator(".av-d-details").innerText(), /search \(minikube\)[\s\S]*Exit code\s+137/);
  await click(".av-detail [role=radio]:has-text('Logs')");
  await wait(".av-d-previous");
  await legacy();
  await click(".av-detail [role=radio]:has-text('Overview')");
  await click(".av-detail [aria-label='Change type']");
  await p.locator(".menu").getByText("Cache", { exact: true }).hover();
  await p.locator(".menu").getByText("Redis", { exact: true }).click();
  await p.locator(".av-d-details").filter({ hasText: "set manually" }).waitFor();
  assert.match(await p.locator(".av-d-title").innerText(), /Redis cache/);
  assert.equal((await mutations()).at(-1).product, "redis");
  await click(".av-detail [aria-label='Change type']");
  await click(".menu :text('Use what Fleet detects')");
  await p.locator(".av-d-title").filter({ hasText: "Worker" }).waitFor();
  assert.equal((await mutations()).at(-1).kind, undefined);
  const before = (await mutations()).length;
  await click(".av-detail [aria-label=Stop]");
  assert.match(await p.locator("[role=dialog]").innerText(), /zero pods/);
  await p.evaluate(() => fixture.replaceIndexer());
  await click("[role=dialog] button:has-text('Stop')");
  await p.getByText(/workload changed/).first().waitFor();
  assert.equal((await mutations()).length, before);
  await click(".av-detail [aria-label=Stop]");
  await click("[role=dialog] button:has-text('Stop')");
  await click(".av-detail [aria-label=Start]");
  await click(".av-detail [aria-label=Restart]");
  assert.deepEqual((await mutations()).slice(-3).map((m) => [m.target, m.action]), [
    ["indexer", "stop"], ["indexer", "start"], ["indexer", "restart"],
  ]);
  assert.ok((await mutations()).slice(-3).every((m) => m.actionToken === "replacement"));
  await select("box");
  await click(label("db"));
  const opens = () => p.evaluate(() => fixture.calls.filter((c) => c.m === "browser.open").length);
  const beforeForward = await opens();
  await click(".av-d-ports button:has-text('Forward')");
  await wait("[data-tip='Stop forwarding port 5432']");
  assert.equal(await opens(), beforeForward);
  assert.equal(await p.getByText("Open in browser", { exact: true }).count(), 0);
  await select("quiet");
  await wait(label("new-value"));
  await active("WatchApplication");
  await click(label("new-value"));
  assert.match(await body(), /unknown/i);
  assert.equal(await p.locator(".av-p-whole, .av-detail [aria-label=Shell]").count(), 0);
  await select("remote");
  await p.locator(".av-state").filter({ hasText: "No applications found" }).waitFor();
  const contexts = () => p.evaluate(() => fixture.calls.filter((v) => v.p?.method === "WatchApplication").at(-1).p.request.contexts);
  assert.deepEqual(await contexts(), []);
  await click("[data-tip='Remote Kubernetes contexts']");
  await click(".menu :text('Staging')");
  await wait(label("pod"));
  assert.deepEqual(await contexts(), ["staging"]);
  await click(label("pod"));
  await wait(".av-detail [aria-label=Shell]:disabled");
  assert.equal(await p.locator(".av-detail .av-d-acts button:enabled").count(), 0);
  await click(".av-detail [data-tip=Close]");
  await click("[data-tip='Remote Kubernetes contexts']");
  await click(".menu :text('Staging')");
  await p.locator(".av-state").filter({ hasText: "No applications found" }).waitFor();
  assert.deepEqual(await contexts(), []);
  await p.evaluate(() => fixture.connected("error"));
  await p.locator(".av-state").filter({ hasText: "connection to Fleet is lost" }).waitFor();
  await active();
  await p.evaluate(() => fixture.connected("connected"));
  await active("WatchApplication");
  await select("box");
  await sameMap();
  // Selection is remembered. A forward from the previous viewer is not.
  await p.locator(".av-detail h2").filter({ hasText: "db" }).waitFor();
  await wait(".av-d-ports button:has-text('Forward')");
  assert.doesNotMatch(await p.locator(".av-d-ports").innerText(), /localhost:50001/);
  await click(".av-detail [data-tip=Close]");
  await p.locator(".tab[data-tip=Application]").click({ button: "right" });
  const popup = p.waitForEvent("popup");
  await click(".menu :text('Move to a window')");
  const q = await popup;
  await q.setViewportSize({ width: 260, height: 700 });
  await q.locator(".av-row").first().waitFor();
  const view = q.getByRole("radiogroup", { name: "Application view" });
  assert.equal(await view.getByRole("radio", { name: "List", checked: true }).count(), 1);
  await view.getByRole("radio", { name: "List" }).press("ArrowLeft");
  await q.locator(".av-block").first().waitFor();
  assert.equal(await view.getByRole("radio", { name: "Map", checked: true }).count(), 1);
  await q.keyboard.press("ArrowRight");
  await q.locator(".av-row").first().waitFor();
  await q.setViewportSize({ width: 320, height: 700 });
  await q.locator(".av-row").first().click();
  await q.locator(".av-detail.is-cover").waitFor();
  await q.keyboard.press("Escape");
  await q.locator('[data-row="db"]').click();
  await q.locator(".av-d-ports").getByRole("button", { name: "Forward", exact: true }).click();
  const stop = q.locator("[data-tip='Stop forwarding port 5432']");
  await stop.waitFor();
  const copyBox = await q.locator(".av-d-ports button.mono").boundingBox();
  const stopBox = await stop.boundingBox();
  assert.ok(stopBox.x + stopBox.width <= 320 && stopBox.y <= copyBox.y && copyBox.y < stopBox.y + stopBox.height);
  await stop.click();
  await q.keyboard.press("Escape");
  await q.locator(".av-p-at").click();
  await q.locator(".av-p-choice").first().waitFor();
  await q.keyboard.press("Escape");
  // Mount fresh details in the pop-out. Once its window has closed the
  // layout still has to respond to the main window's dimensions.
  await q.locator(".av-p-at").click();
  await p.evaluate(() => { fixture.delayWatch = true; });
  await q.locator(".av-p-choice").filter({ hasText: /^worker$/ }).click();
  await q.locator(".av-state").waitFor();
  await p.evaluate(() => fixture.resumeWatch());
  await q.locator('[data-row="other"]').click();
  await q.locator(".av-detail.is-cover").waitFor();
  await q.locator("[data-tip='Back to the main window']").click();
  const panel = p.locator(".av-panel");
  await panel.evaluate((el) => { el.style.width = "580px"; });
  await wait(".av-detail.is-below");
  await panel.evaluate((el) => { el.style.removeProperty("width"); });
  await wait(".av-d-gutter");
  await click(".av-detail [data-tip=Close]");
  await select("box");
  await sameMap();
  await active("WatchApplication");
  await legacy();
  await checkTelemetry(p, { select, click, wait, key, active });
  const requests = await p.evaluate(() => fixture.calls.filter((c) => c.p?.method?.includes("Application")).map((c) => c.p));
  for (const { method, request, target } of requests) {
    assert.deepEqual(target, { gen: 1, containerId: request.instance + "-id" }, method);
    assert.ok(!("target" in request) || method === "ApplicationAction");
  }
  // The remote has the same names and IDs. Its oldest version lacks the
  // panel, a later one can draw the map but has no telemetry calls.
  await p.evaluate(() => fixture.remote(2));
  await active();
  await key("Control+Shift+P");
  await p.keyboard.type("Application");
  await key("Enter");
  await wait(".av-state");
  await select("old");
  await wait(".av-state:has-text('does not support Application')");
  assert.match(await body(), /This daemon does not support Application.*Update the Fleet daemon/s);
  await select("box");
  await sameMap();
  assert.match(await body(), /remote daemon does not support Application telemetry.*Update the Fleet daemon/s);
  assert.equal(await p.locator(".av-p-whole[aria-label=Traces]").count(), 0);
  assert.deepEqual(await p.evaluate(() => fixture.calls.findLast((c) => c.p?.method === "WatchApplication").p.target),
    { gen: 2, containerId: "box-id" });
  // A rebuild reuses the instance and service names. Neither a crash
  // loop nor a selection belongs to the new container.
  await click(".av-p-count.is-failing");
  await wait(".av-detail h2:has-text('worker')");
  await p.evaluate(() => fixture.rebuildBox());
  await wait("[data-label=worker] .av-name:has-text('new worker')");
  assert.equal(await p.locator(".av-p-count.is-failing").count(), 0);
  assert.equal(await p.locator(".av-detail").count(), 0);
  assert.deepEqual(await p.evaluate(() => fixture.calls.findLast((c) => c.p?.method === "WatchApplication").p.target),
    { gen: 2, containerId: "rebuilt" });
  const news = p.locator(".av-said[aria-live=polite]");
  await news.filter({ hasText: "api" }).waitFor({ state: "attached" });
  await p.evaluate(() => fixture.frame({ removedNodes: ["api"] }));
  await p.waitForFunction(() => document.querySelector(".av-said")?.textContent === "");
  await p.evaluate(() => fixture.replaceApi());
  await news.filter({ hasText: "api" }).waitFor({ state: "attached" });
  await click(label("api"));
  await click(".av-detail [aria-label=Shell]");
  await p.waitForFunction(() => fixture.calls.some((c) => c.m === "pty.attach"));
  const shell = await p.evaluate(() => fixture.calls.findLast((c) => c.m === "pty.attach").p);
  assert.deepEqual(shell.command, ["docker", "exec", "-it", "--", "123abc", "sh"]);
  assert.deepEqual(shell.target, { endpoint: "ssh:legacy", gen: 2, containerId: "rebuilt" });
  assert.deepEqual(errors, []);
  console.log("Application browser checks passed");
} catch (error) {
  console.error((await p.locator("body").innerText()).slice(0, 1200), errors);
  throw error;
} finally {
  await b.close();
}
