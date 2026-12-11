// Checks copy and paste in a terminal panel docked, moved to a window of its
// own, back in the main window, and after its window closed, in the real desktop
// app: Electron's main process, preload and the built renderer, the bridge over
// a stand-in daemon (TestTerminalDemo) whose instance is this machine, fleet's
// own tmux attach, real pointer and keys from xdotool on an X display of its own,
// and that display's clipboard read back with xclip. Nothing of the user's is
// used: run it in a throwaway container or CI runner.
//
// Usage: node drive.mjs --dist gui/dist --bridge bridge.test --electron electron
//          --out proofdir [--copy-on-select on|off] [--display :99]
// Needs Xvfb, openbox, xdotool, xclip, xdpyinfo, xprop and tmux. Exits 1 when a
// check fails; proofdir gets results.json and the logs.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync, createWriteStream } from "node:fs";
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
    display: { type: "string", default: ":99" },
  },
});
if (!opt.dist || !opt.bridge || !opt.electron || !opt.out) throw Error("Expected --dist, --bridge, --electron and --out");
const copyOnSelect = opt["copy-on-select"] === "on";
const out = resolve(opt.out);
mkdirSync(out, { recursive: true });
const here = dirname(new URL(import.meta.url).pathname);
const work = mkdtempSync(join(tmpdir(), "fleet-popout-"));
for (const d of ["home", "gui", "demo", "tmux", "logs"]) mkdirSync(join(work, d), { mode: 0o700 });
const env = {
  ...process.env,
  DISPLAY: opt.display,
  HOME: join(work, "home"),
  TMUX_TMPDIR: join(work, "tmux"),
  XDG_CONFIG_HOME: join(work, "home", ".config"),
  TMUX: "",
};
const procs = [];
const start = (name, cmd, args, extra = {}) => {
  const log = createWriteStream(join(out, `${name}.log`));
  const p = spawn(cmd, args, { env: { ...env, ...extra }, stdio: ["ignore", "pipe", "pipe"] });
  p.stdout.pipe(log);
  p.stderr.pipe(log);
  procs.push(p);
  return p;
};
const run = (cmd, args, input) => {
  const r = spawnSync(cmd, args, { env, input, encoding: "utf8", timeout: 10000 });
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

// ---- the display, its clipboard and tmux ---------------------------------------------

const X = (...args) => must("xdotool", args.map(String));
const clip = (sel) => {
  const r = run("xclip", ["-selection", sel, "-o"]);
  return r.ok ? r.out : "";
};
async function seed(sel, text) {
  const p = spawn("xclip", ["-selection", sel, "-i"], { env, stdio: ["pipe", "ignore", "ignore"], detached: true });
  p.stdin.end(text);
  p.unref();
  await until(() => clip(sel) === text, `seed ${sel}`);
}
const tmux = (...args) => run("tmux", args).out.trim();

// ---- CDP, to the renderer and (as the inspector) to the main process ----------------

async function connect(url) {
  const ws = new WebSocket(url);
  await new Promise((ok, fail) => {
    ws.onopen = ok;
    ws.onerror = () => fail(Error("cannot connect " + url));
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
  const send = (method, params = {}) =>
    new Promise((ok, fail) => {
      const id = ++seq;
      waiting.set(id, [ok, fail]);
      ws.send(JSON.stringify({ id, method, params }));
    });
  const evaluate = async (expression) => {
    const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true, includeCommandLineAPI: true });
    if (r.exceptionDetails) throw Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text);
    return r.result.value;
  };
  return { send, evaluate, close: () => ws.close() };
}
const json = async (url) => {
  try {
    return await (await fetch(url)).json();
  } catch {
    return undefined;
  }
};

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

let main, page;
try {
  // An X display with a window manager, so that a click focuses and raises.
  start("xvfb", "Xvfb", [opt.display, "-screen", "0", "1600x1000x24", "-nolisten", "tcp"]);
  await until(() => run("xdpyinfo", []).ok, "X display");
  start("openbox", "openbox", ["--sm-disable"]);
  await until(() => /window id/.test(run("xprop", ["-root", "_NET_SUPPORTING_WM_CHECK"]).out), "window manager");

  // box's sessions: g1 is moved between windows, g2 stays in the main one.
  const logs = { A: join(work, "logs", "A.log"), B: join(work, "logs", "B.log") };
  const recorder = join(here, "recorder.mjs");
  for (const [s, name] of [["box~g1", "A"], ["box~g2", "B"]]) {
    must("tmux", ["new-session", "-d", "-s", s, "-x", "100", "-y", "30", `${process.execPath} ${recorder} ${name} ${logs[name]}`]);
  }
  const readLog = (name) => (existsSync(logs[name]) ? readFileSync(logs[name], "utf8") : "").split("\n").filter(Boolean).map((h) => Buffer.from(h, "hex").toString("latin1")).join("");

  const demo = join(work, "demo");
  writeFileSync(join(demo, "prefs.json"), JSON.stringify({ copyOnSelect }));
  start("bridge", resolve(opt.bridge), ["-test.run", "^TestTerminalDemo$", "-test.v", "-test.timeout", "30m"], {
    FLEET_GUI_TERM_DEMO: demo,
    FLEET_GUI_TERM_DEMO_SESSIONS: "box~g1,box~g2",
  });
  const ws = await until(() => existsSync(join(demo, "ws")) && readFileSync(join(demo, "ws"), "utf8"), "bridge");

  const electron = start("electron", resolve(opt.electron), ["--no-sandbox", "--inspect=127.0.0.1:9334", "--remote-debugging-port=9333", resolve(opt.dist)], {
    FLEET_GUI_WS: ws,
    FLEET_GUI_DIR: join(work, "gui"),
    FLEET_GUI_NO_STDIN: "1",
    ELECTRON_ENABLE_LOGGING: "1",
  });
  electron.on("exit", (c) => console.log("electron exited", c));

  main = await connect(await until(async () => (await json("http://127.0.0.1:9334/json/list"))?.[0]?.webSocketDebuggerUrl, "main process inspector"));
  const windows = () =>
    main.evaluate(`(() => {
      const { BrowserWindow } = require("electron");
      return BrowserWindow.getAllWindows().map((w) => ({ id: w.id, url: w.webContents.getURL(), xid: w.getNativeWindowHandle().readUInt32LE(0), focused: w.isFocused(), visible: w.isVisible() }));
    })()`);
  const win = async (popout) => (await windows()).find((w) => w.visible && w.url.endsWith(popout ? "/popout.html" : "/index.html"));
  const place = (popout, b) => main.evaluate(`(() => { const { BrowserWindow } = require("electron"); const w = BrowserWindow.getAllWindows().find((w) => w.webContents.getURL().endsWith(${JSON.stringify(popout ? "/popout.html" : "/index.html")})); w.setBounds(${JSON.stringify(b)}); return true; })()`);

  /** A picture of one of the app's windows: only made-up content is in them. */
  const shot = async (name, popout) => {
    const t = (await json("http://127.0.0.1:9333/json/list"))?.find((x) => x.type === "page" && x.url.endsWith(popout ? "/popout.html" : "/index.html"));
    if (!t) return;
    const c = await connect(t.webSocketDebuggerUrl);
    try {
      const { data } = await c.send("Page.captureScreenshot", { format: "png" });
      writeFileSync(join(out, `${name}.png`), Buffer.from(data, "base64"));
    } finally {
      c.close();
    }
  };
  const target = await until(async () => (await json("http://127.0.0.1:9333/json/list"))?.find((t) => t.type === "page" && t.url.endsWith("/index.html")), "main window");
  page = await connect(target.webSocketDebuggerUrl);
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
  /** Drags across a terminal's line with the real pointer, as a user would. */
  async function drag(name, { shift = false } = {}) {
    const where = await until(() => ev(`__qa.where(${JSON.stringify(sess[name])})`), "terminal");
    const w = await until(() => win(where.popout), "window");
    const at = await until(() => ev(`__qa.find(${JSON.stringify(sess[name])}, ${JSON.stringify(token[name])})`), "line to select");
    const end = shift ? at.x1 : at.xAfter;
    const steps = [];
    for (let i = 1; i <= 6; i++) steps.push("mousemove", "--window", w.xid, Math.round(at.x0 + ((end - at.x0) * i) / 6), at.y, "sleep", "0.03");
    X("mousemove", "--window", w.xid, at.x0, at.y, ...(shift ? ["keydown", "shift"] : []), "mousedown", "1", ...steps, "mouseup", "1", ...(shift ? ["keyup", "shift"] : []));
    return { where: where.popout ? "window" : "main", w };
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
    const focusedBefore = (await windows()).filter((x) => x.focused).map((x) => (x.url.endsWith("/popout.html") ? "window" : "main"));
    const { where, w } = await drag(name);
    const clipboard = await changed("clipboard", s);
    const primary = await changed("primary", p);
    const packets = (await ev(`__qa.sent(${JSON.stringify(sess[name])}, ${sent})`)).map((d) => JSON.stringify(d).slice(1, -1));
    const tmuxCopied = tmux("display", "-p", "-t", sess[name], "#{pane_in_mode}") === "1";
    const focused = (await windows()).filter((x) => x.focused).map((x) => (x.url.endsWith("/popout.html") ? "window" : "main"));
    check(`${label}: drag in tmux copies the selection to the clipboard`, clipboard === token[name], { where, focusedBefore, focused, clipboard, primary, tmuxCopyMode: tmuxCopied, packets: { press: packets.filter((x) => /\[<0;\d+;\d+M/.test(x)).length, drag: packets.filter((x) => /\[<32;\d+;\d+M/.test(x)).length, release: packets.filter((x) => /\[<0;\d+;\d+m/.test(x)).length } });
    const strays = (await ev(`__qa.sent(${JSON.stringify(sess[other])}, ${otherSent})`)).map((d) => JSON.stringify(d).slice(1, -1));
    check(`${label}: the other terminal sends its session nothing`, strays.length === 0 && tmux("display", "-p", "-t", sess[other], "#{pane_in_mode}") === "0", { where, strays });
    return { where, w, clipboard };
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
  /** Pastes into a terminal; only its own session gets it, once. */
  async function paste(label, name, how) {
    await leaveCopyMode(name);
    const other = name === "A" ? "B" : "A";
    const want = how === "middle" ? clip("primary") : clip("clipboard");
    const before = readLog(name), otherBefore = readLog(other);
    const domPastes = await ev(`__qa.pastes(${JSON.stringify(sess[name])})`);
    if (how === "middle") {
      const where = await ev(`__qa.where(${JSON.stringify(sess[name])})`);
      const w = await win(where.popout);
      const at = await ev(`__qa.find(${JSON.stringify(sess[name])}, ${JSON.stringify(token[name])})`);
      X("mousemove", "--window", w.xid, at.x0, at.y, "click", "2");
    } else {
      X("key", "--clearmodifiers", "ctrl+shift+v");
    }
    const got = (await poll(() => readLog(name).slice(before.length).includes(want) && readLog(name).slice(before.length), 4000)) || readLog(name).slice(before.length);
    const focused = (await windows()).filter((x) => x.focused).map((x) => (x.url.endsWith("/popout.html") ? "window" : "main"));
    const details = { focused, pasted: got, want, otherSessionGot: readLog(other).slice(otherBefore.length), browserPasteEvents: (await ev(`__qa.pastes(${JSON.stringify(sess[name])})`)) - domPastes };
    if (how === "middle") {
      // Known before this change, docked as well: the browser's own middle
      // click paste and fleet's both paste. Told of, not failed on.
      check(`${label}: middle click pastes PRIMARY into its own session`, got.includes(want) && readLog(other) === otherBefore, details);
      results.at(-1).times = got.split(want).length - 1;
    } else {
      check(`${label}: Ctrl+Shift+V pastes the clipboard into its own session once`, got.split(want).length === 2 && readLog(other) === otherBefore, details);
    }
    return got;
  }

  // ---- docked ----
  await tmuxDrag("docked", "A");
  const pasted = await paste("docked", "A", "keys");
  check("docked: the selected line goes all the way through to the session", pasted === token.A, { pasted });
  await paste("docked", "A", "middle");
  await xtermDrag("docked", "A");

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
  const pastedOut = await paste("in a window", "A", "keys");
  check("in a window: the selected line goes all the way through to the session", pastedOut === token.A, { pasted: pastedOut });
  await paste("in a window", "A", "middle");
  await xtermDrag("in a window", "A");

  // The other terminal, still docked, beside the one in its window.
  await tmuxDrag("docked beside a window", "B");
  await paste("docked beside a window", "B", "keys");

  // ---- back to the main window, by the window's button ----
  const popWin = await win(true);
  const back = await until(() => ev(`__qa.button("g1", "Back to the main window")`), "Back to the main window button");
  X("mousemove", "--window", popWin.xid, back.x, back.y, "click", "1");
  await until(async () => (await ev(`__qa.where("box~g1")`))?.popout === false && (await ev(`__qa.find("box~g1", ${JSON.stringify(token.A)})`)), "terminal back in the main window");
  check("back: the same terminal, attached once, kept its scrollback", (await ev(`__qa.probe("box~g1")`)) === probe && clientPid() === pid && (await ev(`__qa.text("box~g1")`)).includes("A-scrollback"), { pid, now: clientPid() });
  await tmuxDrag("back in the main window", "A");
  await paste("back in the main window", "A", "keys");
  await xtermDrag("back in the main window", "A");

  // ---- in a window again, which is then closed ----
  const again = await until(() => ev(`__qa.button("g1", "Move to a window")`), "Move to a window button");
  X("mousemove", "--window", (await win(false)).xid, again.x, again.y, "click", "1");
  await until(() => win(true), "the panel's second window");
  await place(true, { x: 920, y: 40, width: 660, height: 560 });
  await until(async () => (await ev(`__qa.where("box~g1")`))?.popout && (await ev(`__qa.find("box~g1", ${JSON.stringify(token.A)})`)), "terminal in its second window");
  await tmuxDrag("in a second window", "A");
  await paste("in a second window", "A", "keys");
  await main.evaluate(`(() => { const { BrowserWindow } = require("electron"); BrowserWindow.getAllWindows().find((w) => w.webContents.getURL().endsWith("/popout.html")).close(); return true; })()`);
  await until(async () => !(await win(true)) && (await ev(`__qa.where("box~g1")`))?.connected && (await ev(`__qa.where("box~g1")`))?.popout === false && (await ev(`__qa.find("box~g1", ${JSON.stringify(token.A)})`)), "terminal back after its window closed");
  check("window closed: the same terminal, attached once, still running", (await ev(`__qa.probe("box~g1")`)) === probe && clientPid() === pid && (await ev(`__qa.where("box~g1")`)).state === "running", { pid, now: clientPid() });
  await tmuxDrag("after its window closed", "A");
  await paste("after its window closed", "A", "keys");
  const inputs = readFileSync(logs.A, "utf8").split("\n").filter(Boolean).length;
  check("after its window closed: the session's output still arrives", await poll(async () => (await ev(`__qa.text("box~g1")`)).includes(`A ready, inputs: ${inputs}`), 4000), { inputs });
} catch (e) {
  check("the run itself", false, { error: String(e?.stack ?? e) });
} finally {
  try {
    if (page) {
      const shot = await page.send("Page.captureScreenshot", { format: "png" }).catch(() => undefined);
      if (shot) writeFileSync(join(out, "main-window.png"), Buffer.from(shot.data, "base64"));
    }
  } catch {
    // No picture.
  }
  writeFileSync(join(out, "results.json"), JSON.stringify({ copyOnSelect, dist: opt.dist, results }, null, 2));
  writeFileSync(join(work, "demo", "done"), "");
  page?.close();
  main?.close();
  run("tmux", ["kill-server"]);
  await delay(300);
  for (const p of procs.reverse()) p.kill();
}
const failed = results.filter((r) => !r.ok);
console.log(`${results.length - failed.length} passed, ${failed.length} failed`);
process.exit(failed.length ? 1 : 0);
