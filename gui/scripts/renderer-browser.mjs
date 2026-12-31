// Serve an unmodified production renderer with a synthetic bridge, then
// drive it over a private Chromium profile's DevTools connection.
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { join, resolve, extname, sep } from "node:path";
import { tmpdir } from "node:os";
import { setTimeout as delay } from "node:timers/promises";

export async function walkthrough(fixture, run, platform) {
  const [chrome, app, proof] = process.argv.slice(2);
  if (!chrome || !app || !proof) throw Error("Expected Chromium executable, built renderer and evidence directory");
  const root = resolve(app);
  const mime = { ".html": "text/html", ".css": "text/css", ".js": "text/javascript", ".woff2": "font/woff2" };
  const shim = await readFile(fixture, "utf8");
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
  const profile = await mkdtemp(join(tmpdir(), "fleet-renderer-chrome-"));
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
      if (!waiting.has(f.id)) return;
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
      await delay(350); // Allow the panel and graph animations to finish.
      const { data } = await send("Page.captureScreenshot", { format:"png" });
      await writeFile(join(proof,name + ".png"), Buffer.from(data, "base64"));
    };
    await mkdir(proof,{recursive:true});
    diagnose = async () => {
      const dom = await evaluate(`({
        text: document.body?.innerText.slice(0, 4000),
        fixture: window.fixture?.diagnostics?.() ?? window.fixture?.problems,
      })`);
      const { data } = await send("Page.captureScreenshot", { format: "png" });
      await writeFile(join(proof, "failure.png"), Buffer.from(data, "base64"));
      return dom;
    };
    await send("Runtime.enable");
    // A headless Chromium can share a display with other windows. Keyboard
    // routing and :focus checks must exercise this tab in the foreground.
    await send("Emulation.setFocusEmulationEnabled", { enabled: true });
    await send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
    if (platform) await send("Emulation.setUserAgentOverride", { userAgent: await evaluate("navigator.userAgent"), platform });
    await send("Page.navigate", { url: "http://127.0.0.1:" + server.address().port + "/" });
    await run({ proof, errors, until, send, evaluate, exists, cursor, shown, click, snap });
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
    // A Chromium wrapper can leave the browser and its stderr pipe running
    // if sent a signal directly. Ask the browser to close its own process.
    if (ws?.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ id: -1, method: "Browser.close" }));
      ws.close();
      await Promise.race([closed, delay(2000, null, { ref: false })]);
    }
    if (proc.exitCode === null && proc.signalCode === null) proc.kill();
    await closed;
    server.close();
    await rm(profile, { recursive: true, force: true });
  }
}
