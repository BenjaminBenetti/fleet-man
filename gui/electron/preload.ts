// What the page may ask of the desktop. Pop-out windows get the same.
import { contextBridge, ipcRenderer, webUtils } from "electron";

const init = ipcRenderer.sendSync("init") as unknown;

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
  fileStage: (copy: boolean) => ipcRenderer.invoke("file-stage", copy),
  discardStage: (dir: string) => ipcRenderer.invoke("file-discard", dir),
  copyFiles: (paths: string[]) => ipcRenderer.invoke("copy-files", paths),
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
