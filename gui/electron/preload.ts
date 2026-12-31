// What the page may ask of the desktop. Pop-out windows get the same.
import { contextBridge, ipcRenderer, webUtils } from "electron";

const init = ipcRenderer.sendSync("init") as unknown;

// A desktop may request keyboard lock on the whole document without
// changing the window bounds. Fullscreen on a panel or iframe still fills
// the monitor. Observe the owning document, including in pop-out windows.
if (process.platform === "linux" && process.isMainFrame) {
  document.addEventListener("fullscreenchange", () => {
    const element = document.fullscreenElement;
    ipcRenderer.send("html-fullscreen", !!element && element !== document.documentElement);
  });
}

// Cancel a pending Wayland copy if another application takes the clipboard.
// Only observe changes during the download, without reading clipboard data.
let watching: { dir: string; controller: AbortController } | undefined;
function stopWatching(dir = watching?.dir) {
  if (watching && watching.dir === dir) {
    watching.controller.abort();
    watching = undefined;
  }
}
async function fileStage(copy: boolean): Promise<string> {
  const { dir, watch } = await ipcRenderer.invoke("file-stage", copy);
  if (watch) {
    stopWatching();
    const controller = new AbortController();
    watching = { dir, controller };
    navigator.clipboard.addEventListener("clipboardchange", () => {
      void ipcRenderer.invoke("clipboard-changed", dir);
    }, { once: true, signal: controller.signal });
  }
  return dir;
}

contextBridge.exposeInMainWorld("fleetHost", {
  init,
  window: (action: string) => ipcRenderer.invoke("window", action),
  onWindowState: (fn: (s: unknown) => void) => {
    const listener = (_e: unknown, s: unknown) => fn(s);
    ipcRenderer.on("window-state", listener);
    return () => ipcRenderer.removeListener("window-state", listener);
  },
  zoom: (factor: number) => ipcRenderer.invoke("zoom", factor),
  theme: (t: { dark: boolean; bg: string }) => ipcRenderer.invoke("theme", t),
  openExternal: (url: string) => ipcRenderer.invoke("open-external", url),
  allowFrame: (origin: string) => ipcRenderer.invoke("allow-frame", origin),
  showItem: (path: string) => ipcRenderer.invoke("show-item", path),
  writeClipboard: (text: string, selection = false) => ipcRenderer.invoke("clipboard-write", text, selection),
  readClipboard: (selection = false) => ipcRenderer.invoke("clipboard-read", selection),
  clipboardImages: () => ipcRenderer.invoke("clipboard-images"),
  clipboardFiles: () => ipcRenderer.invoke("clipboard-files"),
  fileStage,
  discardStage: (dir: string) => {
    stopWatching(dir);
    return ipcRenderer.invoke("file-discard", dir);
  },
  copyFiles: (paths: string[]) => {
    stopWatching();
    return ipcRenderer.invoke("copy-files", paths);
  },
  dragFiles: (paths: string[]) => ipcRenderer.invoke("drag-files", paths),
  saveTemp: (name: string, data: Uint8Array) => ipcRenderer.invoke("temp-save", name, data),
  removeTemp: (path: string) => ipcRenderer.invoke("temp-remove", path),
  pick: (opts: unknown) => ipcRenderer.invoke("pick", opts),
  savePath: (name: string, filters?: unknown) => ipcRenderer.invoke("save-path", name, filters),
  saveText: (name: string, text: string) => ipcRenderer.invoke("save-text", name, text),
  openText: () => ipcRenderer.invoke("open-text"),
  capture: (name: string, part: unknown) => ipcRenderer.invoke("capture", name, part),
  openFolder: (path: string) => ipcRenderer.invoke("open-folder", path),
  pathForFile: (file: File) => webUtils.getPathForFile(file),
});
