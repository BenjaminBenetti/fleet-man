import type RFB from "@novnc/novnc";
import type { Ref } from "../lib/instance";

export function desktopURL(bridge: string, ref: Ref, id: string, gen: number): string {
  const url = new URL(bridge);
  url.pathname = "/desktop";
  url.searchParams.set("fleet", ref.fleet);
  url.searchParams.set("instance", ref.instance);
  url.searchParams.set("id", id);
  url.searchParams.set("gen", String(gen));
  return url.href;
}

export type Display =
  | { state: "opening" | "reconnecting" }
  | { state: "ready"; client: RFB }
  | { state: "ended" }
  | { state: "failed"; message: string };

// Match desktop.MaxClipboardBytes. Check the JS string length before encoding
// so a large local clipboard never needs a second large allocation.
export function clipboardProblem(text: string): string | undefined {
  const limit = 256 << 10;
  if (text.includes("\0")) return "The desktop clipboard only accepts plain text";
  if (text.length > limit || new TextEncoder().encode(text).length > limit) return "The desktop clipboard accepts up to 256 KiB of text";
}

// Handle only the keys needed to leave the desktop. A panel can lose focus
// without its window losing focus, so noVNC's usual window blur handler won't
// always release a held key when switching to another panel.
function keyboard(screen: HTMLElement, release: () => void): () => void {
  const held = new Map<string, KeyboardEvent>();
  const win = screen.ownerDocument.defaultView!;
  const down = (e: KeyboardEvent) => {
    if (e.ctrlKey && e.altKey && !e.metaKey && !e.shiftKey && e.code === "KeyG") {
      e.preventDefault();
      e.stopPropagation();
      release();
      return;
    }
    held.set(e.code, e);
  };
  const up = (e: KeyboardEvent) => held.delete(e.code);
  const clear = () => {
    for (const e of held.values()) e.target?.dispatchEvent(new win.KeyboardEvent("keyup", e));
    held.clear();
  };
  screen.addEventListener("keydown", down, true);
  screen.addEventListener("keyup", up, true);
  screen.addEventListener("focusout", clear);
  return () => {
    clear();
    screen.removeEventListener("keydown", down, true);
    screen.removeEventListener("keyup", up, true);
    screen.removeEventListener("focusout", clear);
  };
}

/** Attach to an existing desktop. A lost viewer can retry, but never creates
 * or stops the session. Hidden or closed panels dispose of the entire viewer. */
export function attachDesktop(screen: HTMLElement, url: string, events: {
  display: (d: Display) => void;
  clipboard: (text: string) => void;
  release: () => void;
}): () => void {
  const win = screen.ownerDocument.defaultView!;
  const stopKeys = keyboard(screen, events.release);
  let disposed = false;
  let retries = 0;
  let disposeClient: (() => void) | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const connect = async () => {
    let socket: WebSocket | undefined;
    let rfb: RFB | undefined;
    let sizing: ResizeObserver | undefined;
    let reason = "";
    let ended = false;
    let done = false;
    const stop = () => {
      done = true;
      sizing?.disconnect();
      rfb?.disconnect();
      socket?.close();
    };
    disposeClient = stop;

    const fail = (message: string, retry = true) => {
      if (disposed || done) return;
      clearTimeout(timer);
      stop();
      events.clipboard("");
      if (ended) events.display({ state: "ended" });
      else if (retry && retries < 3) {
        events.display({ state: "reconnecting" });
        timer = setTimeout(connect, 1000 * 2 ** retries++);
      } else events.display({ state: "failed", message });
    };

    timer = setTimeout(() => fail("Timed out connecting to the desktop"), 30000);
    try {
      const { default: Client } = await win.loadDesktopViewer();
      if (disposed || done) return;
      socket = new win.WebSocket(url);
      socket.addEventListener("close", (e) => {
        reason = e.reason;
        ended = e.code === 1000;
      });
      // Let a narrow split scale the last useful screen locally. Asking the
      // desktop to reflow to a thumbnail can move windows off screen. Observe
      // before noVNC so this applies before it sends the resize request.
      const resize = () => {
        const fit = screen.clientWidth >= 640 && screen.clientHeight >= 360;
        if (rfb && rfb.resizeSession !== fit) rfb.resizeSession = fit;
      };
      sizing = new win.ResizeObserver(resize);
      sizing.observe(screen);
      const client = new Client(screen, socket, { shared: true });
      rfb = client;
      client.background = "var(--term-bg)";
      client.showDotCursor = true;
      // Scale while the desktop catches up with a resize, and if its
      // compositor has a fixed resolution.
      client.scaleViewport = true;
      resize();
      client.addEventListener("connect", () => {
        if (disposed || done) return;
        clearTimeout(timer);
        timer = setTimeout(() => { retries = 0; }, 5000);
        events.display({ state: "ready", client });
      });
      client.addEventListener("clipboard", (e) => {
        if (!disposed && !done) events.clipboard(e.detail.text);
      });
      client.addEventListener("credentialsrequired", () => fail("The instance requested unexpected desktop credentials", false));
      client.addEventListener("securityfailure", () => fail("The desktop rejected the connection", false));
      client.addEventListener("disconnect", () => {
        rfb = undefined;
        fail(reason || "Lost the connection to the desktop");
      });
    } catch {
      // WebSocket exceptions can include the private bridge URL.
      fail("Could not load the desktop viewer", false);
    }
  };

  events.display({ state: "opening" });
  void connect();
  return () => {
    disposed = true;
    clearTimeout(timer);
    stopKeys();
    disposeClient?.();
  };
}
