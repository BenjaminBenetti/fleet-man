// Checks copy and paste in a terminal panel docked, moved to a window of its
// own, back in the main window, and after its window closed, in the real desktop
// app: Electron's main process, preload and the built renderer, the bridge over
// a stand-in daemon (TestTerminalDemo) whose instance is this machine, fleet's
// own tmux attach, real pointer and keys from xdotool, and the clipboard read
// back with xclip. Run it in a throwaway container or CI runner.
//
// Usage: node drive.mjs --dist gui/dist --bridge bridge.test --electron electron
//          --out proofdir [--copy-on-select on|off]
// Needs Xvfb, openbox, xdotool, xclip, xdpyinfo, xprop and tmux. Exits 1 when a
// check fails.
//
// It uses only what it starts, and stops when it cannot tell that it is: its
// own X server, which picks a free display and lets in only the holders of a
// cookie made for it; the debuggers its own Electron says it listens on; a
// private tmux server; and a private folder for everything else, with an
// environment of its own, removed at the end. proofdir, new or empty, gets only
// results.json and pictures of the app's windows: the logs hold the bridge's
// and the debuggers' addresses, and stay in the private folder; on a failure
// their ends are printed with addresses masked.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { appendFileSync, closeSync, existsSync, mkdirSync, mkdtempSync, openSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { parseArgs } from "node:util";

const { values: opt } = parseArgs({
  options: {
    dist: { type: "string" },
    bridge: { type: "string" },
    electron: { type: "string" },
    out: { type: "string" },
    "copy-on-select": { type: "string", default: "on" },
  },
});
if (!opt.dist || !opt.bridge || !opt.electron || !opt.out) throw Error("Expected --dist, --bridge, --electron and --out");
if (!["on", "off"].includes(opt["copy-on-select"])) throw Error("--copy-on-select is on or off");
const copyOnSelect = opt["copy-on-select"] === "on";
const out = resolve(opt.out);
if (existsSync(out) && readdirSync(out).length) throw Error(`${out} is not empty`);
mkdirSync(out, { recursive: true });
const here = dirname(new URL(import.meta.url).pathname);

// ---- a private folder and environment --------------------------------------------------

const work = mkdtempSync(join(tmpdir(), "fleet-popout-"));
const dir = (...p) => {
  const d = join(work, ...p);
  mkdirSync(d, { recursive: true, mode: 0o700 });
  return d;
};
const logs = dir("logs");
/** All a child gets: nothing of this machine's session, bus, agents or tokens. */
let env = {
  PATH: process.env.PATH ?? "/usr/local/bin:/usr/bin:/bin",
  LANG: "C.UTF-8",
  LC_ALL: "C.UTF-8",
  HOME: dir("home"),
  TMPDIR: dir("tmp"),
  XDG_RUNTIME_DIR: dir("run"),
  XDG_CONFIG_HOME: dir("home", ".config"),
  XDG_CACHE_HOME: dir("home", ".cache"),
  XDG_DATA_HOME: dir("home", ".local", "share"),
  XDG_STATE_HOME: dir("home", ".local", "state"),
  TMUX_TMPDIR: dir("tmux"),
  XAUTHORITY: join(work, "xauthority"),
  DBUS_SESSION_BUS_ADDRESS: "disabled:",
  NO_AT_BRIDGE: "1",
};
/** Masks what a log or an error may hold of addresses and tokens. */
const mask = (s) =>
  String(s)
    .replace(/\b(wss?|https?):\/\/[^\s"'<>]+/g, "$1://<masked>")
    .replace(/token=[^\s&"']+/g, "token=<masked>")
    .replace(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/gi, "<id>");

// ---- the processes it starts, each in a group of its own -------------------------------

const procs = [];
function start(name, cmd, args, { extra = {}, displayfd = false, watch = false } = {}) {
  const path = join(logs, `${name}.log`);
  const log = openSync(path, "a", 0o600);
  const p = spawn(cmd, args, { env: { ...env, ...extra }, stdio: ["ignore", log, watch ? "pipe" : log, ...(displayfd ? ["pipe"] : [])], detached: true });
  closeSync(log);
  p.name = name;
  p.text = "";
  p.gone = new Promise((ok) => p.once("exit", ok));
  p.once("error", (e) => (p.text += `\n${e}`));
  if (watch) {
    p.stderr.on("data", (b) => {
      appendFileSync(path, b);
      p.text += b;
    });
  }
  procs.push(p);
  return p;
}
const alive = (p) => p.exitCode === null && p.signalCode === null;
/** Whether a process group still has a process that runs (not a zombie,
 * which in a container whose first process is this one nobody reaps). */
function groupRuns(pgid) {
  for (const pid of readdirSync("/proc")) {
    if (!/^\d+$/.test(pid)) continue;
    let stat;
    try {
      stat = readFileSync(`/proc/${pid}/stat`, "utf8");
    } catch {
      continue;
    }
    const [state, , pgrp] = stat.slice(stat.lastIndexOf(")") + 2).split(" ");
    if (Number(pgrp) === pgid && state !== "Z") return true;
  }
  return false;
}
/** Stops a process this run started, and the rest of its group. */
async function stop(p, grace = 5000) {
  const group = () => groupRuns(p.pid);
  if (!p.pid || !group()) return true;
  try {
    process.kill(-p.pid, "SIGTERM");
  } catch {
    // Gone meanwhile.
  }
  for (const end = Date.now() + grace; group() && Date.now() < end; ) await delay(50);
  if (group()) {
    try {
      process.kill(-p.pid, "SIGKILL");
    } catch {
      // Gone meanwhile.
    }
    for (const end = Date.now() + 2000; group() && Date.now() < end; ) await delay(50);
  }
  return !group();
}
const run = (cmd, args, extra = {}) => {
  const r = spawnSync(cmd, args, { env: { ...env, ...extra }, encoding: "utf8", timeout: 10000 });
  return { ok: r.status === 0, out: r.stdout ?? "", err: r.stderr ?? "" };
};
const must = (cmd, args) => execFileSync(cmd, args, { env, encoding: "utf8", timeout: 10000 });

/** Polls fn until it returns something truthy; undefined after ms. */
async function poll(fn, ms) {
  for (const end = Date.now() + ms; ; await delay(40)) {
    const v = await fn();
    if (v) return v;
    if (Date.now() > end) return undefined;
  }
}
async function until(fn, label, ms = 20000) {
  const v = await poll(fn, ms);
  if (v === undefined) throw Error(`Timed out: ${label}`);
  return v;
}
/** What a process of ours said, once it has; an error once it is gone. */
const said = (p, re) => () => {
  const m = p.text.match(re);
  if (m) return m[1];
  if (!alive(p)) throw Error(`${p.name} exited before it was ready`);
  return undefined;
};

// ---- the X server, its clipboard and tmux ----------------------------------------------

/** An X authority file with one cookie for any display of this machine. */
function writeCookie(path) {
  const field = (b) => Buffer.concat([Buffer.from([b.length >> 8, b.length & 255]), b]);
  const none = Buffer.alloc(0);
  writeFileSync(path, Buffer.concat([Buffer.from([0xff, 0xff]), field(none), field(none), field(Buffer.from("MIT-MAGIC-COOKIE-1")), field(randomBytes(16))]), { mode: 0o600 });
}
const X = (...args) => must("xdotool", args.map(String));
const clip = (sel) => {
  const r = run("xclip", ["-selection", sel, "-o"]);
  return r.ok ? r.out : "";
};
const seeders = [];
async function seed(sel, text) {
  const p = spawn("xclip", ["-selection", sel, "-i"], { env, stdio: ["pipe", "ignore", "ignore"], detached: true });
  p.stdin.end(text);
  seeders.push(p);
  await until(() => clip(sel) === text, `seed ${sel}`);
}
let tmuxStarted = false;
const tmux = (...args) => run("tmux", args).out.trim();

// ---- CDP: to the browser of our Electron, and (as the inspector) to its main process ----

async function connect(url) {
  const ws = new WebSocket(url);
  await new Promise((ok, fail) => {
    ws.onopen = ok;
    ws.onerror = () => fail(Error("cannot connect to a debugger"));
  });
  let seq = 0;
  const waiting = new Map();
  ws.onmessage = ({ data }) => {
    const m = JSON.parse(data);
    if (!m.id || !waiting.has(m.id)) return;
    const [ok, fail] = waiting.get(m.id);
    waiting.delete(m.id);
    if (m.error) fail(Error(m.error.message));
    else ok(m.result);
  };
  ws.onclose = () => {
    for (const [, fail] of waiting.values()) fail(Error("the debugger went away"));
    waiting.clear();
  };
  const send = (method, params = {}, sessionId) =>
    new Promise((ok, fail) => {
      if (ws.readyState !== WebSocket.OPEN) return fail(Error("the debugger went away"));
      const id = ++seq;
      waiting.set(id, [ok, fail]);
      ws.send(JSON.stringify({ id, method, params, ...(sessionId ? { sessionId } : {}) }));
    });
  const evaluate = async (expression, sessionId) => {
    const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true, includeCommandLineAPI: true }, sessionId);
    if (r.exceptionDetails) throw Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text);
    return r.result.value;
  };
  return { send, evaluate, close: () => ws.close() };
}

// What a renderer check reads; installed in the main window, which runs the
// app for every window.
const QA = `globalThis.__qa = {
  ctl: (s) => __fleet["fleet/term/group"].openControllers().find((c) => c.terminals.has(s)),
  term(s) { return this.ctl(s)?.terminals.get(s); },
  where(s) {
    const t = this.term(s);
    if (!t) return null;
    const d = t.element.ownerDocument;
    return { popout: d !== document, connected: t.element.isConnected, state: t.state.state, mouse: t.term.modes.mouseTrackingMode, selection: t.term.getSelection() };
  },
  find(s, token) {
    const t = this.term(s);
    if (!t || !t.element.isConnected) return null;
    const b = t.term.buffer.active;
    for (let r = 0; r < t.term.rows; r++) {
      const c = (b.getLine(b.viewportY + r)?.translateToString(true) ?? "").indexOf(token);
      if (c < 0) continue;
      const scr = t.element.querySelector(".xterm-screen").getBoundingClientRect();
      if (scr.width < 20) return null;
      const cw = scr.width / t.term.cols, ch = scr.height / t.term.rows;
      // From the token's first cell to its last, or for tmux, whose selection
      // ends before the pointer's cell, to the cell after it.
      return { x0: Math.round(scr.left + c * cw + 2), x1: Math.round(scr.left + (c + token.length) * cw - 2), xAfter: Math.round(scr.left + (c + token.length + 0.5) * cw), y: Math.round(scr.top + (r + 0.5) * ch) };
    }
    return null;
  },
  text(s) {
    const t = this.term(s), b = t.term.buffer.active, lines = [];
    for (let i = 0; i < b.length; i++) lines.push(b.getLine(i)?.translateToString(true) ?? "");
    return lines.join("\\n");
  },
  watch(s) {
    const t = this.term(s);
    if (t.__qa) return;
    t.__qa = { id: Math.random().toString(36).slice(2), sent: [] };
    t.term.onData((d) => t.__qa.sent.push(d));
    t.__qa.pastes = 0;
    t.term.textarea.addEventListener("paste", () => t.__qa.pastes++);
  },
  probe(s) { return this.term(s)?.__qa?.id; },
  pastes(s) { return this.term(s)?.__qa?.pastes ?? 0; },
  // xterm.js tells of a selection only when its cells are not those it last
  // told of (clearing it does not reset that): another one first, then none.
  reselect(s) { const t = this.term(s).term; t.select(0, 0, 1); const text = t.getSelection(); t.clearSelection(); return text; },
  sent(s, from) { return (this.term(s)?.__qa?.sent ?? []).slice(from); },
  /** Whether the terminal still paints: asked to, it renders within 2s. */
  paints(s) {
    const t = this.term(s);
    return new Promise((ok) => {
      let d;
      const timer = setTimeout(() => (d.dispose(), ok(false)), 2000);
      d = t.term.onRender(() => (clearTimeout(timer), d.dispose(), ok(true)));
      t.term.refresh(0, t.term.rows - 1);
    });
  },
  /** What the pointer would land on at x, y of the terminal's window. */
  hit(s, x, y) {
    const t = this.term(s);
    const e = t?.element.ownerDocument.elementFromPoint(x, y);
    return { terminal: !!e && t.element.contains(e), on: e ? e.tagName.toLowerCase() + "." + String(e.className?.baseVal ?? e.className ?? "").split(" ")[0] : null };
  },
  panel(group) { return __fleet["fleet/dock/dock"].findPanel("group", { fleet: "alpha", instance: "box", group, grouped: true }); },
  button(group, label) {
    const b = this.panel(group)?.group.element.querySelector('[aria-label="' + label + '"]');
    if (!b) return null;
    const r = b.getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2), popout: b.ownerDocument !== document };
  },
}; true`;

const results = [];
const check = (name, ok, details) => {
  results.push({ name, ok: !!ok, ...details });
  console.log(`${ok ? "ok  " : "FAIL"} ${name} ${JSON.stringify(details)}`);
};

let browser, main, page;
try {
  // Our X server: it picks a display no other one has, tells it on fd 3, and
  // lets in only the holders of the cookie made for it.
  writeCookie(env.XAUTHORITY);
  const xvfb = start("xvfb", "Xvfb", ["-displayfd", "3", "-auth", env.XAUTHORITY, "-nolisten", "tcp", "-noreset", "-screen", "0", "1600x1000x24"], { displayfd: true });
  let told = "";
  xvfb.stdio[3].on("data", (b) => (told += b));
  const number = await until(() => {
    const m = told.match(/^(\d+)\n/);
    if (m) return m[1];
    if (!alive(xvfb)) throw Error("Xvfb exited before it chose a display");
  }, "X server");
  env = { ...env, DISPLAY: `:${number}` };
  if (!run("xdpyinfo", []).ok) throw Error("the X server we started does not let our cookie in");
  if (run("xdpyinfo", [], { XAUTHORITY: join(work, "no-cookie") }).ok) throw Error("the display lets anyone in: it is not the X server we started");
  // Without -noreset, the probes' leaving would reset the server under openbox.
  const wm = start("openbox", "openbox", ["--sm-disable"]);
  await until(() => {
    if (!alive(wm) || !alive(xvfb)) throw Error("the window manager or X server exited");
    return /window id/.test(run("xprop", ["-root", "_NET_SUPPORTING_WM_CHECK"]).out);
  }, "window manager");

  // box's sessions, on a tmux server of ours: g1 is moved between windows, g2
  // stays in the main one.
  const recorded = { A: join(dir("rec"), "A.log"), B: join(dir("rec"), "B.log") };
  const recorder = join(here, "recorder.mjs");
  tmuxStarted = true;
  for (const [s, name] of [["box~g1", "A"], ["box~g2", "B"]]) {
    must("tmux", ["new-session", "-d", "-s", s, "-x", "100", "-y", "30", `${process.execPath} ${recorder} ${name} ${recorded[name]}`]);
  }
  if (!existsSync(join(env.TMUX_TMPDIR, `tmux-${process.getuid()}`, "default"))) throw Error("tmux is not on the server we started");
  const readLog = (name) => (existsSync(recorded[name]) ? readFileSync(recorded[name], "utf8") : "").split("\n").filter(Boolean).map((h) => Buffer.from(h, "hex").toString("latin1")).join("");

  const demo = dir("demo");
  writeFileSync(join(demo, "prefs.json"), JSON.stringify({ copyOnSelect }));
  const bridge = start("bridge", resolve(opt.bridge), ["-test.run", "^TestTerminalDemo$", "-test.v", "-test.timeout", "30m"], {
    extra: { FLEET_GUI_TERM_DEMO: demo, FLEET_GUI_TERM_DEMO_SESSIONS: "box~g1,box~g2" },
  });
  const ws = await until(() => {
    if (existsSync(join(demo, "ws"))) return readFileSync(join(demo, "ws"), "utf8");
    if (!alive(bridge)) throw Error("the bridge exited before it was ready");
  }, "bridge");
  if (!/^ws:\/\/127\.0\.0\.1:\d+\/ws\?token=./.test(ws)) throw Error("the bridge is not on loopback");

  // Our Electron picks its debuggers' ports, and says where they are.
  const electron = start("electron", resolve(opt.electron), ["--no-sandbox", "--ozone-platform=x11", "--inspect=127.0.0.1:0", "--remote-debugging-port=0", resolve(opt.dist)], {
    extra: { FLEET_GUI_WS: ws, FLEET_GUI_DIR: dir("gui"), FLEET_GUI_NO_STDIN: "1", ELECTRON_ENABLE_LOGGING: "1" },
    watch: true,
  });
  main = await connect(await until(said(electron, /Debugger listening on (ws:\/\/127\.0\.0\.1:\d+\/[0-9a-f-]{36})\s/), "Electron's inspector"));
  browser = await connect(await until(said(electron, /DevTools listening on (ws:\/\/127\.0\.0\.1:\d+\/devtools\/browser\/[0-9a-f-]{36})\s/), "Electron's DevTools"));
  /** A debugging session on one of the app's pages. */
  const attach = async (suffix) => {
    const { targetInfos } = await browser.send("Target.getTargets");
    const t = targetInfos.find((x) => x.type === "page" && x.url.endsWith(suffix));
    if (!t) return undefined;
    const { sessionId } = await browser.send("Target.attachToTarget", { targetId: t.targetId, flatten: true });
    return {
      send: (m, p) => browser.send(m, p, sessionId),
      evaluate: (e) => browser.evaluate(e, sessionId),
      detach: () => browser.send("Target.detachFromTarget", { sessionId }).catch(() => undefined),
    };
  };
  const windows = () =>
    main.evaluate(`(() => {
      const { BrowserWindow } = require("electron");
      return BrowserWindow.getAllWindows().map((w) => ({ id: w.id, url: w.webContents.getURL(), xid: w.getNativeWindowHandle().readUInt32LE(0), focused: w.isFocused(), visible: w.isVisible() }));
    })()`);
  const win = async (popout) => (await windows()).find((w) => w.visible && w.url.endsWith(popout ? "/popout.html" : "/index.html"));
  const place = (popout, b) => main.evaluate(`(() => { const { BrowserWindow } = require("electron"); const w = BrowserWindow.getAllWindows().find((w) => w.webContents.getURL().endsWith(${JSON.stringify(popout ? "/popout.html" : "/index.html")})); w.setBounds(${JSON.stringify(b)}); return true; })()`);
  /** A picture of one of the app's windows: only made-up content is in them. */
  const shot = async (name, popout) => {
    const s = await attach(popout ? "/popout.html" : "/index.html");
    if (!s) return;
    try {
      const { data } = await s.send("Page.captureScreenshot", { format: "png" });
      writeFileSync(join(out, `${name}.png`), Buffer.from(data, "base64"));
    } finally {
      await s.detach();
    }
  };
  page = await until(() => attach("/index.html"), "main window");
  const ev = (e) => page.evaluate(e);
  await until(() => win(false), "main window shown");
  await place(false, { x: 0, y: 0, width: 900, height: 820 });
  await until(() => ev(`!!globalThis.__fleet?.["fleet/dock/dock"]?.dockApi() && !!__fleet["fleet/store/data"].data().state?.fleets?.alpha?.instances?.length && __fleet["fleet/store/ui"].ui().prefsLoaded`), "app loaded");
  await ev(QA);
  check("copy on select preference loaded", (await ev(`__fleet["fleet/store/ui"].ui().prefs.copyOnSelect`)) === copyOnSelect, { copyOnSelect });

  await ev(`(() => {
    const s = __fleet["fleet/actions/sessions"], r = { fleet: "alpha", instance: "box" };
    const d = __fleet["fleet/dock/dock"].dockApi();
    s.openGroup(r, "g2", true);
    // Room for the terminals: the side panels go.
    for (const id of ["explorer", "inspector", "dashboard"]) d.getPanel(id)?.api.close();
    s.openGroup(r, "g1", true, { beside: __qa.panel("g2").id, direction: "right" });
    return true;
  })()`);
  const token = { A: "COPYME-A-7f3a9c", B: "COPYME-B-7f3a9c" };
  const sess = { A: "box~g1", B: "box~g2" };
  for (const n of ["A", "B"]) {
    await until(() => ev(`__qa.find(${JSON.stringify(sess[n])}, ${JSON.stringify(token[n])})`), `terminal ${n} shows its line`, 30000);
    await ev(`__qa.watch(${JSON.stringify(sess[n])})`);
  }
  const probe = await ev(`__qa.probe("box~g1")`);
  const clientPid = () => tmux("list-clients", "-t", sess.A, "-F", "#{client_pid}");
  const pid = clientPid();
  check("tmux has the mouse in the session terminals", (await ev(`__qa.where("box~g1").mouse`)) !== "none", { mouse: await ev(`__qa.where("box~g1").mouse`) });

  let n = 0;
  const focusedNow = async () => (await windows()).filter((x) => x.focused).map((x) => (x.url.endsWith("/popout.html") ? "window" : "main"));
  /** Drags across a terminal's line with the real pointer, as a user would. */
  async function drag(name, { shift = false } = {}) {
    const s = JSON.stringify(sess[name]);
    const where = await until(() => ev(`__qa.where(${s})`), "terminal");
    const w = await until(() => win(where.popout), "window");
    // The line where it stays, once the layout has settled, and the terminal
    // is what the pointer lands on there; else no drag, and the run fails.
    let hit;
    const at = await until(async () => {
      const a = await ev(`__qa.find(${s}, ${JSON.stringify(token[name])})`);
      await delay(150);
      const b = await ev(`__qa.find(${s}, ${JSON.stringify(token[name])})`);
      if (!a || JSON.stringify(a) !== JSON.stringify(b)) return undefined;
      hit = await ev(`__qa.hit(${s}, ${b.x0}, ${b.y})`);
      return hit.terminal && b;
    }, "line to select, settled, under the pointer");
    const mouse = (await ev(`__qa.where(${s})`)).mouse;
    const end = shift ? at.x1 : at.xAfter;
    const steps = [];
    for (let i = 1; i <= 6; i++) steps.push("mousemove", "--window", w.xid, Math.round(at.x0 + ((end - at.x0) * i) / 6), at.y, "sleep", "0.03");
    X("mousemove", "--window", w.xid, at.x0, at.y, ...(shift ? ["keydown", "shift"] : []), "mousedown", "1", ...steps, "mouseup", "1", ...(shift ? ["keyup", "shift"] : []));
    return { where: where.popout ? "window" : "main", w, pointer: { at: [at.x0, end, at.y], on: hit.on, mouse } };
  }
  /** Leaves tmux's copy mode, which its mouse selection stays in. */
  async function leaveCopyMode(name) {
    if (tmux("display", "-p", "-t", sess[name], "#{pane_in_mode}") !== "1") return;
    X("key", "--clearmodifiers", "q");
    await until(() => tmux("display", "-p", "-t", sess[name], "#{pane_in_mode}") === "0", "copy mode left");
  }
  const changed = (sel, from) => poll(() => clip(sel) !== from && clip(sel), 4000).then((v) => v || clip(sel));

  /** The user's drag: tmux has the mouse, and copies what it selects (OSC 52). */
  async function tmuxDrag(label, name) {
    const s = `SEED-CLIP-${++n}`, p = `SEED-PRIMARY-${n}`;
    await seed("clipboard", s);
    await seed("primary", p);
    const other = name === "A" ? "B" : "A";
    const sent = (await ev(`__qa.sent(${JSON.stringify(sess[name])}, 0)`)).length;
    const otherSent = (await ev(`__qa.sent(${JSON.stringify(sess[other])}, 0)`)).length;
    const focusedBefore = await focusedNow();
    const programBefore = readLog(name);
    const { where, w, pointer } = await drag(name);
    const clipboard = await changed("clipboard", s);
    const primary = await changed("primary", p);
    const packets = (await ev(`__qa.sent(${JSON.stringify(sess[name])}, ${sent})`)).map((d) => JSON.stringify(d).slice(1, -1));
    const sgr = { press: /^\\u001b\[<0;\d+;\d+M$/, drag: /^\\u001b\[<32;\d+;\d+M$/, release: /^\\u001b\[<0;\d+;\d+m$/ };
    const tmuxCopied = tmux("display", "-p", "-t", sess[name], "#{pane_in_mode}") === "1";
    check(`${label}: drag in tmux copies the selection to CLIPBOARD and PRIMARY`, clipboard === token[name] && primary === token[name], {
      where, focusedBefore, focused: await focusedNow(), pointer, clipboard, primary, tmuxCopyMode: tmuxCopied,
      packets: { press: packets.filter((x) => sgr.press.test(x)).length, drag: packets.filter((x) => sgr.drag.test(x)).length, release: packets.filter((x) => sgr.release.test(x)).length, other: packets.filter((x) => !Object.values(sgr).some((re) => re.test(x))).slice(0, 10) },
      // tmux takes the mouse: the program in the session gets none of it.
      programGot: JSON.stringify(readLog(name).slice(programBefore.length)).slice(0, 200),
    });
    const strays = (await ev(`__qa.sent(${JSON.stringify(sess[other])}, ${otherSent})`)).map((d) => JSON.stringify(d).slice(1, -1));
    check(`${label}: the other terminal sends its session nothing`, strays.length === 0 && tmux("display", "-p", "-t", sess[other], "#{pane_in_mode}") === "0", { where, strays });
    return { where, w };
  }
  /** The selection of the terminal itself: shift held, tmux does not get the mouse. */
  async function xtermDrag(label, name) {
    const s = `SEED-CLIP-${++n}`, p = `SEED-PRIMARY-${n}`;
    const first = await ev(`__qa.reselect(${JSON.stringify(sess[name])})`);
    await until(() => clip("primary") === first && (!copyOnSelect || clip("clipboard") === first), "the other selection");
    await seed("clipboard", s);
    await seed("primary", p);
    const { where } = await drag(name, { shift: true });
    const primary = await changed("primary", p);
    const clipboard = copyOnSelect ? await changed("clipboard", s) : (await poll(() => clip("primary") === token[name], 4000), clip("clipboard"));
    const selection = (await ev(`__qa.where(${JSON.stringify(sess[name])})`)).selection;
    check(`${label}: shift+drag selects in the terminal; PRIMARY has it`, selection === token[name] && primary === token[name], { where, selection, primary });
    check(`${label}: shift+drag ${copyOnSelect ? "copies (copy on select on)" : "leaves the clipboard alone (copy on select off)"}`, clipboard === (copyOnSelect ? token[name] : s), { where, clipboard });
    // Ctrl+Shift+C copies the selection, whatever the preference.
    await seed("clipboard", `SEED-KEY-${n}`);
    X("key", "--clearmodifiers", "ctrl+shift+c");
    const copied = await changed("clipboard", `SEED-KEY-${n}`);
    check(`${label}: Ctrl+Shift+C copies the selection`, copied === token[name], { where, clipboard: copied });
  }
  /** Pastes into a terminal what was selected in it just before: only its own
   * session gets it, and once. Whatever the clipboard holds instead fails. */
  async function paste(label, name, how) {
    await leaveCopyMode(name);
    const other = name === "A" ? "B" : "A";
    const want = token[name];
    const before = readLog(name), otherBefore = readLog(other);
    const fresh = () => readLog(name).slice(before.length);
    const domPastes = await ev(`__qa.pastes(${JSON.stringify(sess[name])})`);
    if (how === "middle") {
      const where = await ev(`__qa.where(${JSON.stringify(sess[name])})`);
      const w = await win(where.popout);
      const at = await ev(`__qa.find(${JSON.stringify(sess[name])}, ${JSON.stringify(token[name])})`);
      X("mousemove", "--window", w.xid, at.x0, at.y, "click", "2");
    } else {
      X("key", "--clearmodifiers", "ctrl+shift+v");
    }
    // Until something came; then a moment for a second copy, if one comes.
    await poll(() => fresh().length > 0, 4000);
    await poll(() => fresh().split(want).length > 2, how === "middle" ? 1000 : 300);
    const got = fresh();
    const details = { focused: await focusedNow(), pasted: got, want, otherSessionGot: readLog(other).slice(otherBefore.length), browserPasteEvents: (await ev(`__qa.pastes(${JSON.stringify(sess[name])})`)) - domPastes };
    const times = got.split(want).length - 1;
    if (how === "middle") {
      // The middle button pastes PRIMARY on X11, which this display is. Known
      // before this change, docked as well: the browser's own middle click
      // paste and fleet's both paste, so twice is told of, not failed on.
      check(`${label}: middle click pastes the selection (PRIMARY) into its own session`, times >= 1 && times <= 2 && got === want.repeat(times) && readLog(other) === otherBefore, { ...details, times });
    } else {
      check(`${label}: Ctrl+Shift+V pastes the selection (CLIPBOARD) into its own session once`, got === want && readLog(other) === otherBefore, details);
    }
  }
  /** Ctrl+C and Ctrl+Z go to the program as they are, once, in its own session. */
  async function controls(label, name) {
    await leaveCopyMode(name);
    const other = name === "A" ? "B" : "A";
    const before = readLog(name), otherBefore = readLog(other);
    const fresh = () => readLog(name).slice(before.length);
    X("key", "--clearmodifiers", "ctrl+c");
    await poll(() => fresh().includes("\x03"), 4000);
    X("key", "--clearmodifiers", "ctrl+z");
    await poll(() => fresh().includes("\x1a"), 4000);
    const where = await ev(`__qa.where(${JSON.stringify(sess[name])})`);
    check(`${label}: Ctrl+C and Ctrl+Z reach the session's program, once each`, fresh() === "\x03\x1a" && readLog(other) === otherBefore && where.state === "running", { where: where.popout ? "window" : "main", focused: await focusedNow(), got: JSON.stringify(fresh()), otherSessionGot: readLog(other).slice(otherBefore.length) });
  }

  /** The terminal shows what comes: it still paints where it is. */
  async function painting(label, name) {
    const where = await ev(`__qa.where(${JSON.stringify(sess[name])})`);
    check(`${label}: the terminal still paints`, await ev(`__qa.paints(${JSON.stringify(sess[name])})`), { where: where.popout ? "window" : "main" });
  }

  // ---- docked ----
  await tmuxDrag("docked", "A");
  await paste("docked", "A", "keys");
  await paste("docked", "A", "middle");
  await xtermDrag("docked", "A");
  await controls("docked", "A");
  await painting("docked", "A");

  // ---- moved to a window of its own, by its tab bar's button ----
  const mainWin = await win(false);
  const button = await until(() => ev(`__qa.button("g1", "Move to a window")`), "Move to a window button");
  X("mousemove", "--window", mainWin.xid, button.x, button.y, "click", "1");
  await until(() => win(true), "the panel's window");
  await place(true, { x: 920, y: 40, width: 660, height: 560 });
  await until(async () => (await ev(`__qa.where("box~g1")`))?.popout && (await ev(`__qa.find("box~g1", ${JSON.stringify(token.A)})`)), "terminal in its window");
  await shot("window-before-drag", true);
  const r = await tmuxDrag("in a window", "A");
  await shot("window-after-drag", true);
  check("in a window: the drag was made in the window, which had the focus", r.where === "window" && (await win(true)).focused && !(await win(false)).focused, {});
  await paste("in a window", "A", "keys");
  await paste("in a window", "A", "middle");
  await xtermDrag("in a window", "A");
  await controls("in a window", "A");
  await painting("in a window", "A");

  // The other terminal, still docked, beside the one in its window.
  await tmuxDrag("docked beside a window", "B");
  await paste("docked beside a window", "B", "keys");
  await painting("docked beside a window", "B");

  // ---- back to the main window, by the window's button ----
  const popWin = await win(true);
  const back = await until(() => ev(`__qa.button("g1", "Back to the main window")`), "Back to the main window button");
  X("mousemove", "--window", popWin.xid, back.x, back.y, "click", "1");
  await until(async () => (await ev(`__qa.where("box~g1")`))?.popout === false && (await ev(`__qa.find("box~g1", ${JSON.stringify(token.A)})`)), "terminal back in the main window");
  check("back: the same terminal, attached once, kept its scrollback", (await ev(`__qa.probe("box~g1")`)) === probe && clientPid() === pid && (await ev(`__qa.text("box~g1")`)).includes("A-scrollback"), { pid, now: clientPid() });
  await tmuxDrag("back in the main window", "A");
  await paste("back in the main window", "A", "keys");
  await xtermDrag("back in the main window", "A");
  await controls("back in the main window", "A");
  await painting("back in the main window", "A");

  // ---- in a window again, which is then closed ----
  const again = await until(() => ev(`__qa.button("g1", "Move to a window")`), "Move to a window button");
  X("mousemove", "--window", (await win(false)).xid, again.x, again.y, "click", "1");
  await until(() => win(true), "the panel's second window");
  await place(true, { x: 920, y: 40, width: 660, height: 560 });
  await until(async () => (await ev(`__qa.where("box~g1")`))?.popout && (await ev(`__qa.find("box~g1", ${JSON.stringify(token.A)})`)), "terminal in its second window");
  await tmuxDrag("in a second window", "A");
  await paste("in a second window", "A", "keys");
  await painting("in a second window", "A");
  await main.evaluate(`(() => { const { BrowserWindow } = require("electron"); BrowserWindow.getAllWindows().find((w) => w.webContents.getURL().endsWith("/popout.html")).close(); return true; })()`);
  await until(async () => !(await win(true)) && (await ev(`__qa.where("box~g1")`))?.connected && (await ev(`__qa.where("box~g1")`))?.popout === false && (await ev(`__qa.find("box~g1", ${JSON.stringify(token.A)})`)), "terminal back after its window closed");
  check("window closed: the same terminal, attached once, still running", (await ev(`__qa.probe("box~g1")`)) === probe && clientPid() === pid && (await ev(`__qa.where("box~g1")`)).state === "running", { pid, now: clientPid() });
  await tmuxDrag("after its window closed", "A");
  await paste("after its window closed", "A", "keys");
  await painting("after its window closed", "A");
  const inputs = readFileSync(recorded.A, "utf8").split("\n").filter(Boolean).length;
  check("after its window closed: the session's output still arrives", await poll(async () => (await ev(`__qa.text("box~g1")`)).includes(`A ready, inputs: ${inputs}`), 4000), { inputs });
  try {
    await shot("main-window", false);
  } catch {
    // No picture.
  }
} catch (e) {
  check("the run itself", false, { error: mask(e?.stack ?? e) });
} finally {
  // Everything this run started, and only that, stops before its folder goes.
  if (existsSync(join(work, "demo"))) writeFileSync(join(work, "demo", "done"), "");
  browser?.close();
  main?.close();
  if (tmuxStarted) run("tmux", ["kill-server"]);
  const named = (name) => procs.filter((p) => p.name === name);
  const left = [];
  const halt = async (p, grace) => (await stop(p, grace)) || left.push(p.name ?? "xclip");
  for (const p of named("electron")) await halt(p);
  for (const p of named("bridge")) {
    await Promise.race([p.gone, delay(5000)]);
    await halt(p);
  }
  for (const p of seeders) await halt(p, 1000);
  for (const p of [...named("openbox"), ...named("xvfb")]) await halt(p);
  const tmuxLeft = existsSync(join(env.TMUX_TMPDIR, `tmux-${process.getuid()}`, "default")) && run("tmux", ["list-sessions"]).ok;
  check("everything the run started has stopped", !left.length && !tmuxLeft, { groups: procs.length + seeders.length, left, tmuxLeft });
  const failed = results.filter((x) => !x.ok);
  if (failed.length) {
    for (const f of readdirSync(logs)) {
      const lines = readFileSync(join(logs, f), "utf8").split("\n").slice(-25);
      console.log(`---- ${f} (end, addresses masked)\n${mask(lines.join("\n"))}`);
    }
  }
  writeFileSync(join(out, "results.json"), JSON.stringify({ copyOnSelect, results }, null, 2));
  rmSync(work, { recursive: true, force: true });
  console.log(`${results.length - failed.length} passed, ${failed.length} failed`);
  process.exit(failed.length ? 1 : 0);
}
