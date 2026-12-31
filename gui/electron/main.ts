// The Electron main process: windows, and the few things only it can do. All
// fleet work happens in the bridge (the `fleet gui` process that started this
// one); the renderer talks to it over a loopback WebSocket.
import { app, BrowserWindow, clipboard, ClipboardItem, dialog, ipcMain, Menu, nativeImage, nativeTheme, net, protocol, screen, session, shell, webFrameMain } from "electron";
import type { IpcMainEvent, IpcMainInvokeEvent, MenuItemConstructorOptions, WebContents } from "electron";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, normalize, sep } from "node:path";
import { createInterface } from "node:readline";
import { pathToFileURL } from "node:url";
import { copiedImages, FileClipboard, fileSelection, FILE_LISTS } from "./clipboard";

const ws = process.env["FLEET_GUI_WS"] ?? "";
const dir = process.env["FLEET_GUI_DIR"] ?? join(app.getPath("home"), ".fleet", "gui");
const devURL = process.env["FLEET_GUI_DEV_URL"];
const mac = process.platform === "darwin";
const renderer = join(__dirname, "renderer");
/** The user's plugins as the bridge built them (internal/gui/plugins). */
const plugins = join(dir, "plugins");
const origin = "fleet-gui://app";

app.setName("Fleet");
app.setPath("userData", join(dir, "electron-data"));
protocol.registerSchemesAsPrivileged([
  { scheme: "fleet-gui", privileges: { standard: true, secure: true, supportFetchAPI: true, codeCache: true, corsEnabled: true } },
]);

interface Prefs {
  nativeFrame?: boolean;
  windowBg?: string;
}

function prefs(): Prefs {
  try {
    return JSON.parse(readFileSync(join(dir, "prefs.json"), "utf8")) as Prefs;
  } catch {
    return {};
  }
}

interface Bounds {
  x?: number;
  y?: number;
  width: number;
  height: number;
  maximized?: boolean;
}

const boundsPath = join(dir, "window.json");

function savedBounds(): Bounds {
  const fallback = { width: 1440, height: 900 };
  try {
    const b = JSON.parse(readFileSync(boundsPath, "utf8")) as Bounds;
    if (!(b.width > 300 && b.height > 200)) return fallback;
    const visible = screen.getAllDisplays().some((d) => {
      const a = d.workArea;
      return b.x !== undefined && b.y !== undefined && b.x < a.x + a.width - 80 && b.x + b.width > a.x + 80 && b.y >= a.y - 20 && b.y < a.y + a.height - 80;
    });
    return visible ? b : { width: b.width, height: b.height, maximized: b.maximized };
  } catch {
    return fallback;
  }
}

function saveBounds(win: BrowserWindow): void {
  try {
    mkdirSync(dirname(boundsPath), { recursive: true });
    writeFileSync(boundsPath, JSON.stringify({ ...win.getNormalBounds(), maximized: win.isMaximized() }));
  } catch {
    // The window opens at its default size next time.
  }
}

function external(url: string): void {
  if (/^https?:\/\//i.test(url)) void shell.openExternal(url);
}

const desktopKeyboardLock = process.platform === "linux";
const webPreferences = {
  preload: join(__dirname, "preload.cjs"),
  contextIsolation: true,
  nodeIntegration: false,
  sandbox: true,
  spellcheck: false,
  backgroundThrottling: false,
  // Chromium reserves system shortcuts only in HTML fullscreen. On Linux
  // the document itself can enter that mode for a desktop in a split pane.
  // The preload distinguishes it from a real fullscreen panel or editor.
  disableHtmlFullscreenWindowResize: desktopKeyboardLock,
};

let main: BrowserWindow | undefined;

function frameOptions(): Electron.BrowserWindowConstructorOptions {
  if (mac) return { titleBarStyle: "hiddenInset", trafficLightPosition: { x: 14, y: 13 } };
  return prefs().nativeFrame ? {} : { frame: false };
}

function createMain(): void {
  const b = savedBounds();
  const win = new BrowserWindow({
    ...b,
    minWidth: 640,
    minHeight: 420,
    show: false,
    title: "Fleet",
    icon: join(__dirname, "renderer", "icon.png"),
    backgroundColor: prefs().windowBg ?? "#1c1d1f",
    autoHideMenuBar: true,
    webPreferences,
    ...frameOptions(),
  });
  main = win;
  if (b.maximized) win.maximize();
  win.once("ready-to-show", () => win.show());
  // A renderer that never paints must not leave an invisible app.
  setTimeout(() => {
    if (!win.isDestroyed() && !win.isVisible()) win.show();
  }, 4000);
  win.on("close", () => saveBounds(win));
  win.on("closed", () => {
    main = undefined;
    for (const w of BrowserWindow.getAllWindows()) w.destroy();
    app.quit();
  });
  if (devURL) void win.loadURL(devURL);
  else void win.loadURL(`${origin}/index.html`);
}

function windowState(win: BrowserWindow) {
  return { maximized: win.isMaximized(), fullscreen: win.isFullScreen(), visible: win.isVisible() && !win.isMinimized() };
}

// With background throttling off, a hidden window's document can still report
// itself visible. Tell each renderer, including pop-outs, about its own window.
app.on("browser-window-created", (_e, win) => {
  const send = () => {
    if (!win.isDestroyed() && !win.webContents.isDestroyed()) win.webContents.send("window-state", windowState(win));
  };
  win.on("maximize", send).on("unmaximize", send).on("enter-full-screen", send).on("leave-full-screen", send);
  win.on("show", send).on("hide", send).on("minimize", send).on("restore", send);
});

// Only undo native fullscreen that this document asked us to enter.
const htmlFullscreen = new WeakSet<BrowserWindow>();
function resizeForFullscreen(win: BrowserWindow, enter: boolean) {
  if (enter) {
    if (win.isFullScreen()) return;
    htmlFullscreen.add(win);
    win.setFullScreen(true);
  } else if (htmlFullscreen.delete(win)) {
    win.setFullScreen(false);
  }
}

/** Whether contents belong to one of our own pages. */
function ours(url: string): boolean {
  return url.startsWith(origin + "/") || (!!devURL && url.startsWith(devURL));
}

app.on("web-contents-created", (_e, contents: WebContents) => {
  contents.on("will-navigate", (e, url) => {
    if (!ours(url)) {
      e.preventDefault();
      external(url);
    }
  });
  contents.on("will-attach-webview", (e) => e.preventDefault());
  contents.setWindowOpenHandler(({ url }) => {
    const path = new URL(url, origin).pathname;
    if (ours(url) && path.endsWith("/popout.html")) {
      return {
        action: "allow",
        overrideBrowserWindowOptions: {
          title: "Fleet",
          icon: join(__dirname, "renderer", "icon.png"),
          backgroundColor: prefs().windowBg ?? "#1c1d1f",
          autoHideMenuBar: true,
          minWidth: 320,
          minHeight: 200,
          webPreferences,
          // Pop-outs keep the desktop's own frame: their whole surface is dock.
          frame: true,
          titleBarStyle: "default",
        },
      };
    }
    external(url);
    return { action: "deny" };
  });
  const restoreWindow = () => {
    const win = BrowserWindow.fromWebContents(contents);
    if (win) resizeForFullscreen(win, false);
  };
  contents.on("leave-html-full-screen", restoreWindow);
  contents.on("render-process-gone", (_ev, details) => {
    restoreWindow();
    console.error("renderer gone:", details.reason);
    if (main && contents === main.webContents && details.reason !== "clean-exit") main.reload();
  });
});

function trusted(e: IpcMainEvent | IpcMainInvokeEvent): boolean {
  const frame = e.senderFrame ?? (e.frameId !== undefined ? webFrameMain.fromId(e.processId, e.frameId) : undefined);
  return !!frame && ours(frame.url);
}

function handle(channel: string, fn: (win: BrowserWindow, ...args: never[]) => unknown): void {
  ipcMain.handle(channel, (e, ...args) => {
    const win = BrowserWindow.fromWebContents(e.sender);
    if (!trusted(e) || !win) throw new Error("forbidden");
    return fn(win, ...(args as never[]));
  });
}

ipcMain.on("init", (e) => {
  e.returnValue = trusted(e)
    ? { ws, platform: process.platform, nativeFrame: !!prefs().nativeFrame, home: app.getPath("home"), electron: process.versions.electron, desktopKeyboardLock }
    : undefined;
});

ipcMain.on("html-fullscreen", (e, enter: boolean) => {
  if (!desktopKeyboardLock || !trusted(e) || e.senderFrame !== e.sender.mainFrame) return;
  const win = BrowserWindow.fromWebContents(e.sender);
  if (win) resizeForFullscreen(win, enter === true);
});

handle("window", (win, action: string) => {
  switch (action) {
    case "minimize":
      return win.minimize();
    case "maximize":
      return win.isMaximized() ? win.unmaximize() : win.maximize();
    case "fullscreen":
      return win.setFullScreen(!win.isFullScreen());
    case "close":
      return win.close();
    case "focus":
      if (win.isMinimized()) win.restore();
      return win.focus();
    case "devtools":
      return win.webContents.toggleDevTools();
    case "state":
      return windowState(win);
  }
  return undefined;
});
handle("zoom", (_win, factor: number) => {
  const f = Math.min(2, Math.max(0.6, factor));
  for (const w of BrowserWindow.getAllWindows()) w.webContents.setZoomFactor(f);
});
handle("theme", (_win, t: { dark: boolean; bg: string }) => {
  nativeTheme.themeSource = t.dark ? "dark" : "light";
  for (const w of BrowserWindow.getAllWindows()) w.setBackgroundColor(t.bg);
});
handle("open-external", (_win, url: string) => external(url));
/** The origins of the editor panels' VS Code (the bridge's proxies): their
 * pages use the clipboard as ours do. */
const editors = new Set<string>();
handle("allow-frame", (_win, origin: string) => {
  if (/^http:\/\/127\.0\.0\.1:\d{1,5}$/.test(origin)) editors.add(origin);
});
function editor(url: string): boolean {
  try {
    return editors.has(new URL(url).origin);
  } catch {
    return false;
  }
}
handle("open-folder", async (_win, path: string) => {
  if (statSync(path, { throwIfNoEntry: false })?.isDirectory()) await shell.openPath(path);
});
handle("capture", async (win, name: string, part: Electron.Rectangle) => {
  // The page's pixels are the window's times its zoom.
  const z = win.webContents.getZoomFactor();
  const rect = { x: Math.round(part.x * z), y: Math.round(part.y * z), width: Math.round(part.width * z), height: Math.round(part.height * z) };
  const image = await win.webContents.capturePage(rect);
  if (image.isEmpty()) throw new Error("the window cannot be captured while it is hidden");
  const shots = join(dir, "shots");
  mkdirSync(shots, { recursive: true });
  const path = join(shots, `${name.replace(/[^a-z0-9-]/g, "")}.png`);
  writeFileSync(path, image.toPNG());
  return path;
});
handle("show-item", (_win, path: string) => shell.showItemInFolder(path));
const ozone = app.commandLine.getSwitchValue("ozone-platform");
const wayland = process.platform === "linux" && (ozone === "wayland" || (ozone !== "x11" &&
  (!!process.env.WAYLAND_DISPLAY || process.env.XDG_SESSION_TYPE === "wayland")));
const fileClipboard = new FileClipboard(wayland, clipboardData, (formats) => clipboard.write([new ClipboardItem(formats)]));
const board = (selection: boolean) => (selection && process.platform === "linux" ? clipboard.selection : clipboard);
handle("clipboard-write", (_win, text: string, selection: boolean) => {
  const dest = board(selection);
  if (dest === clipboard) fileClipboard.cancel();
  return dest.writeText(text);
});
handle("clipboard-read", (_win, selection: boolean) => board(selection).readText());

// Pictures on their way into an instance and files on the way out.
let tempDir = "";
function tempFolder(prefix: string): string {
  tempDir ||= mkdtempSync(join(tmpdir(), "fleet-gui-"));
  return mkdtempSync(join(tempDir, prefix));
}
function saveTemp(name: string, data: Uint8Array): string {
  const path = join(tempFolder("t-"), name.replace(/[^\w.-]+/g, "_").slice(-80));
  writeFileSync(path, data, { mode: 0o600 });
  return path;
}
app.on("quit", () => tempDir && rmSync(tempDir, { recursive: true, force: true }));
handle("temp-save", (_win, name: string, data: Uint8Array) => saveTemp(name, data));
handle("temp-remove", (_win, path: string) => {
  const own = dirname(normalize(path));
  if (tempDir && dirname(own) === tempDir && own.startsWith(join(tempDir, "t-"))) rmSync(own, { recursive: true, force: true });
});
async function clipboardLists(): Promise<string[]> {
  const lists = await Promise.all(FILE_LISTS.map((f) => clipboardData(f, true)));
  return lists.map((l) => l?.toString("utf8") ?? "");
}
handle("clipboard-changed", (_win, dir: string) => fileClipboard.cancel(dir));
handle("clipboard-files", async () => {
  const pending = await fileClipboard.current();
  if (pending) return { pending, paths: [] };
  return fileSelection(await clipboardLists(), clipboardPicture);
});
handle("clipboard-images", async () => {
  const lists = await clipboardLists();
  const text = await clipboard.readText().catch(() => "");
  const files = copiedImages([...lists, text]);
  if (files.length || text) return files;
  const image = await clipboardPicture();
  return image ? [image] : [];
});

// Screenshots and browser images normally arrive as PNG. Some Linux
// clipboard owners offer only the original encoded format.
async function clipboardPicture(): Promise<string | undefined> {
  for (const ext of ["png", "jpeg", "gif", "webp"]) {
    const bytes = await clipboardData("image/" + ext);
    if (bytes?.length) return saveTemp("image." + ext, bytes);
  }
}
// Native drags and pastes need real files for as long as another app
// might read them. The bridge fills one private folder per selection.
handle("file-stage", async (_win, copy: boolean) => {
  const dir = tempFolder("files-");
  try {
    if (copy) await fileClipboard.reserve(dir);
    return { dir, watch: copy && wayland };
  } catch (err) {
    discardStage(dir);
    throw err;
  }
});
function isStage(dir: string): boolean {
  return !!tempDir && dirname(dir) === tempDir && dir.startsWith(join(tempDir, "files-"));
}
function discardStage(dir: string) {
  fileClipboard.cancel(dir);
  if (dir === normalize(dir) && isStage(dir)) rmSync(dir, { recursive: true, force: true });
}
handle("file-discard", (_win, dir: string) => discardStage(dir));
function checkStaged(paths: string[]): void {
  if (!paths.length || !paths.every((p) => p === normalize(p) && isStage(dirname(p)) && existsSync(p))) throw new Error("Files are no longer available");
}
handle("copy-files", (_win, paths: string[]) => {
  checkStaged(paths);
  return fileClipboard.publish(paths, !!BrowserWindow.getFocusedWindow());
});
handle("drag-files", (win, paths: string[]) => {
  checkStaged(paths);
  const icon = nativeImage.createFromPath(join(renderer, "icon.png")).resize({ width: 32 });
  win.webContents.startDrag({ file: paths[0]!, files: paths, icon });
});
async function clipboardData(type: string, allFiles = false): Promise<Buffer | undefined> {
  for (const type_ of [type, `electron application/osclipboard;format="${type}"`]) {
    try {
      if (!(await clipboard.has(type_))) continue;
      const files: string[] = [];
      for (const item of await clipboard.read()) {
        if (!item.types.includes(type_)) continue;
        const data = await item.getType(type_);
        if (!(data instanceof Blob) || !data.size) continue;
        if (!allFiles) return Buffer.from(await data.arrayBuffer());
        files.push(await data.text());
      }
      if (files.length) return Buffer.from(files.join("\n"));
    } catch (e) {
      console.error("clipboard:", type_, e);
    }
  }
  return undefined;
}
handle("pick", async (win, opts: { directory?: boolean; title?: string; multiple?: boolean; filters?: Electron.FileFilter[] }) => {
  const r = await dialog.showOpenDialog(win, {
    title: opts.title,
    filters: opts.filters,
    properties: [opts.directory ? "openDirectory" : "openFile", ...(opts.multiple ? (["multiSelections"] as const) : [])],
  });
  return r.canceled ? [] : r.filePaths;
});
handle("save-path", async (win, name: string, filters?: Electron.FileFilter[]) => {
  const r = await dialog.showSaveDialog(win, { defaultPath: join(app.getPath("downloads"), name), filters });
  return r.canceled ? "" : r.filePath;
});
handle("save-text", async (win, name: string, text: string) => {
  const r = await dialog.showSaveDialog(win, { defaultPath: join(app.getPath("downloads"), name) });
  if (r.canceled || !r.filePath) return "";
  writeFileSync(r.filePath, text);
  return r.filePath;
});
handle("open-text", async (win) => {
  const r = await dialog.showOpenDialog(win, { properties: ["openFile"] });
  const path = r.filePaths[0];
  return r.canceled || !path ? undefined : { path, text: readFileSync(path, "utf8") };
});

function buildMenu(): void {
  if (!mac) {
    // No menu: its accelerators (ctrl+w, ctrl+r, …) belong to the terminals.
    Menu.setApplicationMenu(null);
    return;
  }
  const template: MenuItemConstructorOptions[] = [
    { role: "appMenu" },
    {
      label: "Edit",
      submenu: [{ role: "undo" }, { role: "redo" }, { type: "separator" }, { role: "cut" }, { role: "copy" }, { role: "paste" }, { role: "selectAll" }],
    },
    { label: "Window", submenu: [{ role: "minimize" }, { role: "zoom" }, { role: "togglefullscreen" }, { type: "separator" }, { role: "front" }] },
  ];
  Menu.setApplicationMenu(Menu.buildFromTemplate(template));
}

const CSP = [
  "default-src 'self'",
  "connect-src 'self' ws://127.0.0.1:*",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data: blob:",
  "media-src blob:",
  "font-src 'self' data:",
  "worker-src 'self' blob:",
  // A plugin may show a page; its own origin keeps it out of this one.
  "frame-src http: https:",
  "frame-ancestors 'none'",
  "object-src 'none'",
  "base-uri 'none'",
].join("; ");

async function serveRenderer(req: Request): Promise<Response> {
  const url = new URL(req.url);
  const file = decodeURIComponent(url.pathname);
  const root = file.startsWith("/plugins/") ? plugins : renderer;
  const path = normalize(join(root, root === plugins ? file.slice("/plugins".length) : file));
  if (url.host !== "app" || !path.startsWith(root + sep) || !existsSync(path)) return new Response("not found", { status: 404 });
  const res = await net.fetch(pathToFileURL(path).toString());
  const headers = new Headers(res.headers);
  headers.set("Content-Security-Policy", CSP);
  headers.set("Cache-Control", "no-cache");
  // A page of the dev server's loads plugins from here.
  if (devURL && root === plugins) headers.set("Access-Control-Allow-Origin", new URL(devURL).origin);
  return new Response(res.body, { status: res.status, headers });
}

function raise(): void {
  if (!main) return;
  if (main.isMinimized()) main.restore();
  main.show();
  main.focus();
}

// The bridge's end of our stdin: "focus" raises the window, its end means the
// bridge is gone.
if (ws && !process.env["FLEET_GUI_NO_STDIN"]) {
  const lines = createInterface({ input: process.stdin });
  lines.on("line", (line) => {
    if (line.trim() === "focus") raise();
  });
  lines.on("close", () => app.quit());
}

app.on("window-all-closed", () => app.quit());

void app.whenReady().then(() => {
  protocol.handle("fleet-gui", serveRenderer);
  session.defaultSession.setPermissionRequestHandler((wc, permission, done, details) =>
    done(
      (ours(details.requestingUrl) && (permission === "notifications" || permission === "clipboard-sanitized-write" || permission === "clipboard-read" || permission === "fullscreen" ||
        (permission === "keyboardLock" && details.isMainFrame && desktopKeyboardLock && wc.isFocused()) ||
        (permission === "pointerLock" && details.isMainFrame))) ||
        (editor(details.requestingUrl) && (permission === "clipboard-sanitized-write" || permission === "clipboard-read" || permission === "fullscreen")),
    ),
  );
  buildMenu();
  createMain();
});
