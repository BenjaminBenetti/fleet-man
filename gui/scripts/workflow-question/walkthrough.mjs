// Drive the production Fleet renderer over Chrome DevTools Protocol.
// Usage: node walkthrough.mjs /path/to/chrome gui/dist/renderer /path/to/proof
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { join, resolve, extname, sep } from "node:path";
import { tmpdir } from "node:os";
import { setTimeout as delay } from "node:timers/promises";

const [chrome, app, proof] = process.argv.slice(2);
if (!chrome || !app || !proof) throw Error("Expected Chromium executable, built renderer and evidence directory");
const root = resolve(app);
const mime = { ".html": "text/html", ".css": "text/css", ".js": "text/javascript", ".woff2": "font/woff2" };
const shim = await readFile(new URL("./browser-fixture.js", import.meta.url), "utf8");
const server = createServer(async (req, res) => {
  const path = resolve(root, "." + (req.url === "/" ? "/index.html" : req.url));
  if (!path.startsWith(root + sep)) return res.writeHead(404).end();
  try {
    let data = await readFile(path);
    if (path.endsWith("/index.html")) data = data.toString().replace("<head>", "<head><script>" + shim + "</script>");
    res.writeHead(200, { "Content-Type": mime[extname(path)] || "application/octet-stream" }).end(data);
  } catch { res.writeHead(404).end(); }
});
await new Promise(r => server.listen(0, "127.0.0.1", r));
const profile = await mkdtemp(join(tmpdir(), "fleet-question-chrome-"));
const proc = spawn(chrome, ["--headless", "--disable-gpu", "--disable-dev-shm-usage", "--disable-background-networking", "--no-first-run", "--disable-extensions", "--remote-debugging-port=0", "--user-data-dir=" + profile, "about:blank"], { stdio: ["ignore","ignore","pipe"] });
let stderr = "";
proc.stderr.on("data", b => { stderr = (stderr + b).slice(-1800); });
const closed = new Promise(r => { proc.once("error", r); proc.once("close", r); });
const errors = [];
let ws, diagnose;
try {
  const until = async (fn, label) => {
    for (let n = 0; n < 150; n++) {
      if (proc.exitCode !== null) throw Error("Chromium exited: " + stderr);
      const v = await fn(); if (v) return v;
      await delay(125);
    }
    throw Error("Timeout: " + label + "; renderer errors " + JSON.stringify(errors));
  };
  const port = await until(async () => (await readFile(join(profile, "DevToolsActivePort"), "utf8").catch(() => "")).split("\n")[0], "browser startup");
  const pages = await (await fetch("http://127.0.0.1:" + port + "/json/list")).json();
  ws = new WebSocket(pages.find(p => p.type === "page").webSocketDebuggerUrl);
  await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
  const waiting = new Map();
  let seq = 0;
  ws.onmessage = ({ data }) => {
    const f = JSON.parse(data);
    if (f.method === "Runtime.exceptionThrown" && errors.length < 8) errors.push((f.params.exceptionDetails.exception?.description ?? f.params.exceptionDetails.text).slice(0, 1200));
    if (!f.id) return;
    const [ok, fail] = waiting.get(f.id); waiting.delete(f.id);
    if (f.error) fail(Error(f.error.message)); else ok(f.result);
  };
  const send = (method, params = {}) => new Promise((r, j) => {
    const id = ++seq; waiting.set(id, [r,j]); ws.send(JSON.stringify({ id, method, params }));
  });
  const evaluate = async (expression) => {
    const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true });
    if (r.exceptionDetails) throw Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text);
    return r.result.value;
  };
  const exists = s => evaluate("!!document.querySelector(" + JSON.stringify(s) + ")");
  const cursor = s => evaluate("getComputedStyle(document.querySelector(" + JSON.stringify(s) + ")).cursor");
  const shown = s => until(() => exists(s), s);
  const click = async s => { await shown(s); await evaluate("document.querySelector(" + JSON.stringify(s) + ").click()"); };
  const snap = async name => {
    await evaluate("document.fonts.ready.then(() => true)");
    await delay(350); // Allow the production graph fit animation to finish.
    const { data } = await send("Page.captureScreenshot", { format:"png" });
    await writeFile(join(proof,name + ".png"), Buffer.from(data, "base64"));
  };
  await mkdir(proof,{recursive:true});
  diagnose = async () => {
    const dom = await evaluate(`({
      text: document.body?.innerText.slice(0, 4000),
      marks: [...document.querySelectorAll('[aria-label="Waiting for user"]')].slice(0, 10).map(el => el.outerHTML.slice(0, 300)),
      fixture: window.fixture && { attaches: fixture.attaches.length, resolves: fixture.resolves.length, notes: fixture.desktop.length, errors: fixture.problems.slice(0, 6).map(s => s.slice(0, 600)) }
    })`);
    const { data } = await send("Page.captureScreenshot", { format: "png" });
    await writeFile(join(proof, "failure.png"), Buffer.from(data, "base64"));
    return dom;
  };
  await send("Runtime.enable");
  await send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
  await send("Page.navigate", { url: "http://127.0.0.1:" + server.address().port + "/" });
  const mark = "[aria-label='Waiting for user']";
  const row = ".instance-row " + mark, graph = ".react-flow__node[data-id='review']";
  await shown(".instance-row");
  assert.equal(await exists(row), false);
  await evaluate("fixture.ask(); fixture.publish()");
  await shown(row);
  assert.equal(await evaluate("fixture.desktop.length"), 1);
  assert.equal(await evaluate("document.querySelector('.bell-count').textContent"), "1");
  const color = await evaluate("getComputedStyle(document.querySelector(" + JSON.stringify(row) + ")).color");
  const themeBlue = await evaluate(`(() => {
    const probe = document.createElement("span");
    probe.style.color = "var(--c-blue)";
    document.body.append(probe);
    const value = getComputedStyle(probe).color;
    probe.remove();
    return value;
  })()`);
  assert.equal(color, themeBlue);
  await click(".bell button");
  await shown(".activity-row " + mark);
  assert.equal(await cursor(".activity-row.has-unread .grow"), "pointer");
  await snap("01-instance-run");
  await click(".activity-row.has-unread");
  await shown(".run-row " + mark);
  await shown(".run-head " + mark);
  await shown(graph + " " + mark);
  assert.equal(await exists(".react-flow__node[data-id='verify'] " + mark), false);
  assert.equal(await exists(".react-flow__node[data-id='prepare'] " + mark), false);
  await shown(".run-notes");
  // Controls inside selectable text keep the hand over their labels and icons.
  assert.equal(await cursor(".visit .btn > span"), "pointer");
  assert.equal(await cursor(".visit .btn > svg"), "pointer");
  assert.equal(await cursor(".run-note .wrap-text"), "text");
  await snap("02-asking-stage");
  await click(graph + " button");
  await until(() => evaluate("fixture.attaches.length === 1"), "graph action opened exact terminal");
  const compareTarget = async (n, source = "claude") => {
    const { target, request } = await evaluate("fixture.episodes[" + JSON.stringify(source) + "]");
    const attach = await evaluate("fixture.attaches[" + n + "]");
    for (const [key, value] of Object.entries({ ...target, ...request })) assert.equal(attach[key], value, key);
  };
  await compareTarget(0);
  await evaluate("fixture.desktop[0].onclick()");
  await until(() => evaluate("fixture.attaches.length === 2"), "notification opened exact terminal");
  await compareTarget(1);
  await evaluate("fixture.answer(); fixture.desktop[0].onclick()");
  await until(async () => await exists(".run-notes") && !await exists(row) && !await exists(".run-head " + mark) && !await exists(graph + " " + mark) && !await exists(".run-row " + mark), "live marks cleared");
  await until(() => evaluate("document.querySelector('.run-head')?.getBoundingClientRect().width > 0"), "expired notification returned to visible run detail");
  assert.equal(await evaluate("fixture.resolves.length"), 3);
  assert.equal(await evaluate("fixture.attaches.length"), 2);
  assert.equal(await evaluate("document.querySelectorAll('.run-note').length"), 1);
  assert.equal(await evaluate("fixture.desktop.length"), 1);
  assert.equal(await exists(".bell-count"), false);
  assert.equal(await evaluate("document.querySelector('.run-head').innerText.includes('running')"), true);
  await snap("03-answered");

  // A second, test-only source sends the same raw episode id from another
  // pane. A late click on the first episode must stay on the run.
  const peer = ".react-flow__node[data-id='verify']";
  await evaluate("fixture.ask('fixture'); fixture.publish()");
  await shown(row);
  await shown(".run-row " + mark);
  await shown(".run-head " + mark);
  await shown(peer + " " + mark);
  assert.equal(await exists(graph + " " + mark), false);
  assert.equal(await evaluate("fixture.desktop.length"), 2);
  assert.equal(await evaluate("fixture.desktop[1].options.body"), "Waiting for user input");
  assert.equal(await evaluate("document.querySelector('.instance-row').innerText.includes('Claude')"), false);
  await snap("04-fixture-source");
  await evaluate("fixture.desktop[0].onclick()");
  await until(() => evaluate("fixture.resolves.length === 4"), "rechecking the original episode");
  assert.equal(await evaluate("fixture.attaches.length"), 2);
  await click(peer + " button");
  await until(() => evaluate("fixture.attaches.length === 3"), "second source graph action");
  await compareTarget(2, "fixture");
  await evaluate("fixture.desktop[1].onclick()");
  await until(() => evaluate("fixture.attaches.length === 4"), "second source notification");
  await compareTarget(3, "fixture");
  await evaluate("fixture.answer(); fixture.desktop[1].onclick()");
  await until(async () => await exists(".run-notes") && !await exists(row) && !await exists(peer + " " + mark) && !await exists(".run-row " + mark) && !await exists(".run-head " + mark), "second source cleared");
  assert.equal(await evaluate("fixture.attaches.length"), 4);
  assert.equal(await evaluate("document.querySelectorAll('.run-note').length"), 2);
  const result = await evaluate("({target:fixture.attaches[0], fixtureTarget:fixture.attaches[2], resolves:fixture.resolves, desktop:fixture.desktop.map(n => ({ title:n.title, ...n.options })), seen:fixture.prefs.seenNotifications})");
  assert.notEqual(result.desktop[0].tag, result.desktop[1].tag);
  for (const n of result.desktop) assert.ok(result.seen?.includes(n.tag));
  // Chromium can defer a ResizeObserver delivery for one frame as Dockview
  // switches tabs. Keep those messages with the evidence. The assertions
  // above wait for the visible run and its settled state after the switch.
  const browserMessages = await evaluate("fixture.problems");
  assert.deepEqual(browserMessages.filter(s => s.trim() !== "ResizeObserver loop completed with undelivered notifications."), []);
  assert.deepEqual(errors, []);
  await writeFile(join(proof,"renderer-checks.json"), JSON.stringify({ chrome: (await send("Browser.getVersion")).product, color, browserMessages, checks: ["instance, run list and detail marked", "only asking graph stage marked", "one alert and unread entry", "graph and desktop open exact second-round session and pane", "answer clears live state, keeps history, expired click opens run", "test-only source: neutral label, distinct read and terminal targets for identical raw episode ids"], ...result }, null, 2) + "\n");
} catch (e) {
  await mkdir(proof, { recursive: true });
  let dom;
  if (diagnose && ws?.readyState === WebSocket.OPEN && proc.exitCode === null) {
    dom = await Promise.race([diagnose().catch(String), delay(3000, "Chrome diagnostics timed out")]);
  }
  const diagnostic = { message: String(e).slice(0, 1500), errors, dom, stderr };
  await writeFile(join(proof, "renderer-failure.json"), JSON.stringify(diagnostic, null, 2) + "\n");
  console.error(JSON.stringify(diagnostic));
  throw e;
} finally {
  if (ws) ws.close();
  proc.kill(); await closed; server.close(); await rm(profile,{ recursive:true, force:true });
}
