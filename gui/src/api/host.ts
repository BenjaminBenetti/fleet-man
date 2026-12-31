/** What the Electron preload exposes (electron/preload.ts). */
export interface Host {
  init: { ws: string; platform: "linux" | "darwin" | "win32"; nativeFrame: boolean; home: string; electron: string; desktopKeyboardLock?: boolean };
  window(action: "minimize" | "maximize" | "fullscreen" | "close" | "focus" | "devtools" | "state"): Promise<WindowState | undefined>;
  onWindowState(fn: (s: WindowState) => void): () => void;
  zoom(factor: number): Promise<void>;
  theme(t: { dark: boolean; bg: string }): Promise<void>;
  openExternal(url: string): Promise<void>;
  /** Lets the page of an editor panel's VS Code, at origin, use the clipboard.
   * Not in a browser, which has no desktop. */
  allowFrame?(origin: string): Promise<void>;
  showItem(path: string): Promise<void>;
  writeClipboard(text: string, selection?: boolean): Promise<void>;
  readClipboard(selection?: boolean): Promise<string>;
  /** The images that were copied, as files of this machine: copied files as they
   * are, a picture in a temporary file. Nothing when text was copied. */
  clipboardImages(): Promise<string[]>;
  /** Copied files or a temporary image from the clipboard. Plain text is ignored. */
  clipboardFiles(): Promise<{ paths: string[]; pending?: string; temporary?: boolean }>;
  /** Download into this private folder before a desktop paste or drag. */
  fileStage(copy: boolean): Promise<string>;
  discardStage(dir: string): Promise<void>;
  /** "focus" leaves the files ready for a foreground copy on Wayland. */
  copyFiles(paths: string[]): Promise<boolean | "focus">;
  dragFiles(paths: string[]): Promise<void>;
  saveTemp(name: string, data: Uint8Array): Promise<string>;
  /** Removes a temporary file, and leaves any other alone. */
  removeTemp(path: string): Promise<void>;
  pick(opts: { directory?: boolean; title?: string; multiple?: boolean; filters?: FileFilter[] }): Promise<string[]>;
  /** Asks where to save a file; "" when the user does not. */
  savePath(name: string, filters?: FileFilter[]): Promise<string>;
  saveText(name: string, text: string): Promise<string>;
  openText(): Promise<{ path: string; text: string } | undefined>;
  pathForFile(file: File): string;
  /** Takes a picture of a part of the window: a PNG of this machine. */
  capture(name: string, part: { x: number; y: number; width: number; height: number }): Promise<string>;
  /** Opens a folder in the desktop's file manager. */
  openFolder(path: string): Promise<void>;
}

export interface FileFilter {
  name: string;
  extensions: string[];
}

export interface WindowState {
  maximized: boolean;
  fullscreen: boolean;
  visible: boolean;
}

declare global {
  interface Window {
    fleetHost: Host;
  }
}

export const host: Host = window.fleetHost;
export const mac = host?.init.platform === "darwin";

/** A dropped file's path on this machine; each window only knows its own files. */
export function pathOf(file: File, doc: Document): string {
  const h = (doc.defaultView as Window | null)?.fleetHost ?? host;
  return h.pathForFile(file);
}

export async function copyText(text: string): Promise<void> {
  await host.writeClipboard(text);
}
