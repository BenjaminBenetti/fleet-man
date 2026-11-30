/** What the Electron preload exposes (electron/preload.ts). */
export interface Host {
  init: { ws: string; platform: "linux" | "darwin" | "win32"; nativeFrame: boolean; home: string; electron: string };
  window(action: "minimize" | "maximize" | "fullscreen" | "close" | "focus" | "devtools" | "state"): Promise<WindowState | undefined>;
  onWindowState(fn: (s: WindowState) => void): () => void;
  zoom(factor: number): Promise<void>;
  theme(t: { dark: boolean; bg: string }): Promise<void>;
  openExternal(url: string): Promise<void>;
  showItem(path: string): Promise<void>;
  writeClipboard(text: string, selection?: boolean): Promise<void>;
  readClipboard(selection?: boolean): Promise<string>;
  pick(opts: { directory?: boolean; title?: string; multiple?: boolean }): Promise<string[]>;
  saveText(name: string, text: string): Promise<string>;
  openText(): Promise<{ path: string; text: string } | undefined>;
  pathForFile(file: File): string;
}

export interface WindowState {
  maximized: boolean;
  fullscreen: boolean;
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
