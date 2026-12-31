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
    // Esc ends pointer capture without blurring the canvas or giving up
    // keyboard lock. Release any keys the application was using to move.
    if (e.code === "Escape" && screen.ownerDocument.pointerLockElement === screen) {
      clear();
      return;
    }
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

// noVNC 1.7 redirects drags through a document-wide overlay. If the panel
// loses focus mid-drag, release through that same overlay at the last known
// position so both the guest and noVNC clear their held buttons.
function watchDrag(screen: HTMLElement) {
  const doc = screen.ownerDocument as Document & { captureElement?: Element };
  const win = doc.defaultView!;
  let last: MouseEvent | undefined;
  const track = (e: MouseEvent) => { last = e.buttons ? e : undefined; };
  const clear = () => {
    const event = last;
    last = undefined;
    if (!event || doc.captureElement !== event.target) return;
    doc.getElementById("noVNC_mouse_capture_elem")?.dispatchEvent(new win.MouseEvent("mouseup", {
      clientX: event.clientX, clientY: event.clientY, bubbles: true, cancelable: true,
    }));
  };
  screen.addEventListener("mousedown", track, true);
  screen.addEventListener("mousemove", track, true);
  screen.addEventListener("mouseup", track, true);
  screen.addEventListener("focusout", clear);
  win.addEventListener("blur", clear);
  return () => {
    clear();
    screen.removeEventListener("mousedown", track, true);
    screen.removeEventListener("mousemove", track, true);
    screen.removeEventListener("mouseup", track, true);
    screen.removeEventListener("focusout", clear);
    win.removeEventListener("blur", clear);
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
    const stopDrag = watchDrag(screen);
    let socket: WebSocket | undefined;
    let rfb: RFB | undefined;
    let reason = "";
    let ended = false;
    let done = false;
    const stop = () => {
      done = true;
      stopDrag();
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
      // noVNC 1.7 compares getBoundingClientRect() with the integer guest
      // size before flooring its request, then checks again on each reply.
      // Fractional splits and Electron zoom would resize forever. Use the
      // same whole CSS pixels as noVNC's own resize observer.
      const Base = Client as new (...args: ConstructorParameters<typeof Client>) =>
        RFB & { _requestRemoteResize(): void };
      let visibleSize = { w: 0, h: 0 };
      class PanelClient extends Base {
        _screenSize() {
          // A resize reply can arrive while the panel is briefly hidden.
          // Scaling the canvas to zero would leave no click target if the
          // panel reappears at the same size before the next observer tick.
          const w = screen.clientWidth, h = screen.clientHeight;
          if (w && h) visibleSize = { w, h };
          return visibleSize;
        }

        _requestRemoteResize() {
          // A reply or timer can request a resize before the observer sees
          // a hidden panel. Keep anything below Xvnc's minimum local.
          if (screen.clientWidth >= 32 && screen.clientHeight >= 32) super._requestRemoteResize();
        }
      }
      const client = new PanelClient(screen, socket, { shared: true });
      rfb = client;
      client.background = "var(--term-bg)";
      // Nested compositors draw the pointer themselves and send an empty
      // cursor. Honor it as well as the real cursor shapes sent by Xvnc.
      client.showDotCursor = false;
      // Scale while the desktop catches up with a resize, and if its
      // compositor has a fixed resolution.
      client.scaleViewport = true;
      client.resizeSession = true;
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
