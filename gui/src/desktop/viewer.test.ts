import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { attachDesktop, clipboardProblem, desktopURL, type Display } from "./viewer";

const ref = { fleet: "project+1", instance: "instance & test" };
const id = "11223344556677889900aabbccddeeff";
const url = desktopURL("ws://127.0.0.1:45732/ws?token=bridge", ref, id, 7);

it("keeps the loopback bridge credentials and scopes the stream to one daemon and session", () => {
  const u = new URL(url);
  expect(u.origin).toBe("ws://127.0.0.1:45732");
  expect(u.pathname).toBe("/desktop");
  expect(Object.fromEntries(u.searchParams)).toEqual({ ...ref, token: "bridge", id, gen: "7" });
});

it("bounds explicit clipboard transfers by UTF-8 bytes", () => {
  const text = "β".repeat(128 << 10);
  expect(clipboardProblem(text)).toBeUndefined();
  expect(clipboardProblem(text + "x")).toContain("256 KiB");
  expect(clipboardProblem("abc\0def")).toContain("plain text");
});

class Socket extends EventTarget {
  constructor(readonly url: string) { super(); }
  close = vi.fn();
  drop(code = 1006, reason = "") {
    this.dispatchEvent(Object.assign(new Event("close"), { code, reason }));
  }
}

class Key extends Event {
  code: string;
  ctrlKey?: boolean;
  altKey?: boolean;
  constructor(type: string, e: Pick<Key, "code" | "ctrlKey" | "altKey">) {
    super(type, { cancelable: true });
    this.code = e.code;
    this.ctrlKey = e.ctrlKey;
    this.altKey = e.altKey;
  }
}

class Mouse extends Event {
  constructor(type: string, readonly init: MouseEventInit) { super(type); }
  get buttons() { return this.init.buttons ?? 0; }
  get clientX() { return this.init.clientX ?? 0; }
  get clientY() { return this.init.clientY ?? 0; }
}

function viewer(width = 1280, height = 800) {
  const states: Display["state"][] = [];
  const clipboard = vi.fn();
  const release = vi.fn();
  class Client extends EventTarget {
    resizeSession = false;
    scaleViewport = false;
    showDotCursor = true;
    resize = vi.fn();
    disconnect = vi.fn(() => this.dispatchEvent(new Event("disconnect")));
    constructor(readonly target: HTMLElement, readonly socket: Socket, readonly options: { shared: boolean }) {
      super();
      clients.push(this);
      socket.addEventListener("close", this.disconnect);
    }
    connect() {
      this.dispatchEvent(new Event("connect"));
      this._requestRemoteResize();
    }
    _screenSize() {
      const rect = this.target.getBoundingClientRect();
      return { w: rect.width, h: rect.height };
    }
    _requestRemoteResize() {
      if (this.resizeSession) this.resize(this._screenSize());
    }
    copy(text: string) { this.dispatchEvent(new CustomEvent("clipboard", { detail: { text } })); }
  }
  const clients: Client[] = [];
  const win = Object.assign(new EventTarget(), {
    WebSocket: Socket, KeyboardEvent: Key, MouseEvent: Mouse, loadDesktopViewer: vi.fn(async () => ({ default: Client })),
  });
  const overlay = new EventTarget();
  const doc = { defaultView: win, captureElement: undefined as HTMLElement | undefined, getElementById: () => overlay };
  const dimensions = (w: number, h: number) => ({
    clientWidth: Math.round(w), clientHeight: Math.round(h),
    getBoundingClientRect: () => ({ width: w, height: h }),
  });
  const screen = Object.assign(new EventTarget(), dimensions(width, height), { ownerDocument: doc }) as unknown as HTMLElement;
  const display = vi.fn((d: Display) => { states.push(d.state); });
  const stop = attachDesktop(screen, url, { display, clipboard, release });
  const size = (w: number, h: number) => Object.assign(screen, dimensions(w, h));
  return { states, clipboard, release, screen, stop, clients, display, size, doc, overlay };
}

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

it("loads a shared, resizable display in the panel's own window and detaches on close", async () => {
  const v = viewer();
  await Promise.resolve();
  const client = v.clients[0]!;
  expect(client.socket.url).toBe(url);
  expect(client.target).toBe(v.screen);
  expect(client.options.shared).toBe(true);
  expect(client.showDotCursor).toBe(false);
  expect(client.resizeSession && client.scaleViewport).toBe(true);
  client.connect();
  client.copy("hello");
  expect(v.clipboard).toHaveBeenCalledExactlyOnceWith("hello");
  v.stop();
  client.copy("stale");
  expect(v.clipboard).toHaveBeenCalledOnce();
  expect(client.disconnect).toHaveBeenCalledOnce();
  expect(client.socket.close).toHaveBeenCalledOnce();
  await vi.runAllTimersAsync();
  expect(v.states).toEqual(["opening", "ready"]);
  expect(v.clients).toHaveLength(1);
});

it("fits fractional splits, page zoom and full screen to whole guest pixels", async () => {
  const v = viewer(401.5, 761.2);
  await Promise.resolve();
  const client = v.clients[0]!;
  client.connect();
  expect(client.resize).toHaveBeenCalledExactlyOnceWith({ w: 402, h: 761 });
  // A 712 × 450 CSS box measured at 110% page zoom in Electron.
  v.size(711.988586, 449.999969);
  client._requestRemoteResize();
  expect(client.resize).toHaveBeenLastCalledWith({ w: 712, h: 450 });
  v.size(1920, 1049);
  client._requestRemoteResize();
  expect(client.resize).toHaveBeenLastCalledWith({ w: 1920, h: 1049 });
  v.size(32, 32);
  client._requestRemoteResize();
  expect(client.resize).toHaveBeenLastCalledWith({ w: 32, h: 32 });
  v.stop();
});

it("resumes guest resizing after a hidden panel, below-minimum size or reconnect", async () => {
  const v = viewer(0, 0);
  await Promise.resolve();
  const client = v.clients[0]!;
  client.connect();
  expect(client.resize).not.toHaveBeenCalled();
  v.size(950, 520);
  client._requestRemoteResize();
  v.size(31, 520);
  client._requestRemoteResize();
  v.size(950, 31);
  client._requestRemoteResize();
  v.size(0, 0);
  // A delayed server reply can run before the next ResizeObserver callback.
  client._requestRemoteResize();
  expect(client._screenSize()).toEqual({ w: 950, h: 520 });
  expect(client.resize).toHaveBeenCalledExactlyOnceWith({ w: 950, h: 520 });
  expect(client.scaleViewport).toBe(true);
  client.socket.drop();
  v.size(530.75, 709.1);
  await vi.advanceTimersByTimeAsync(1000);
  const replacement = v.clients[1]!;
  replacement.connect();
  expect(replacement.resize).toHaveBeenCalledExactlyOnceWith({ w: 531, h: 709 });
  expect(replacement.showDotCursor).toBe(false);
  v.stop();
});

it("does not start an attach after an async viewer load when the tab has since closed", async () => {
  const v = viewer();
  v.stop();
  await vi.runAllTimersAsync();
  expect(v.clients).toHaveLength(0);
  expect(v.states).toEqual(["opening"]);
});

it("releases held keys on panel focus changes and reserves Ctrl+Alt+G for Fleet", () => {
  const v = viewer();
  const sent: string[] = [];
  v.screen.addEventListener("keyup", (e) => sent.push(e.code));
  v.screen.dispatchEvent(new Key("keydown", { code: "ControlLeft" }));
  v.screen.dispatchEvent(new Key("keydown", { code: "KeyG" }));
  v.screen.dispatchEvent(new Key("keyup", { code: "KeyG" }));
  expect(v.release).not.toHaveBeenCalled();
  v.screen.dispatchEvent(new Key("keydown", { code: "AltLeft" }));
  expect(v.screen.dispatchEvent(new Key("keydown", { code: "KeyG", ctrlKey: true, altKey: true }))).toBe(false);
  expect(v.release).toHaveBeenCalledOnce();
  v.screen.dispatchEvent(new Event("focusout"));
  v.stop();
  expect(sent).toEqual(["KeyG", "ControlLeft", "AltLeft"]);
});

it("releases held guest keys on pointer escape without needing a focus change", () => {
  const v = viewer();
  const sent: string[] = [];
  v.screen.addEventListener("keyup", (e) => sent.push(e.code));
  Object.assign(v.doc, { pointerLockElement: v.screen });
  v.screen.dispatchEvent(new Key("keydown", { code: "ShiftLeft" }));
  v.screen.dispatchEvent(new Key("keydown", { code: "KeyW" }));
  v.screen.dispatchEvent(new Key("keydown", { code: "Escape" }));
  expect(sent).toEqual(["ShiftLeft", "KeyW"]);
  expect(v.release).not.toHaveBeenCalled();
  v.stop();
});

it.each(["focusout", "blur", "close"])("releases noVNC drags on %s at the last cursor position", (event) => {
  const v = viewer();
  const released = vi.fn();
  v.overlay.addEventListener("mouseup", released);
  v.screen.dispatchEvent(new Mouse("mousedown", { buttons: 1, clientX: 100, clientY: 200 }));
  v.doc.captureElement = v.screen;
  v.screen.dispatchEvent(new Mouse("mousemove", { buttons: 1, clientX: 310, clientY: 240 }));
  if (event === "blur") v.doc.defaultView.dispatchEvent(new Event(event));
  if (event === "focusout") v.screen.dispatchEvent(new Event(event));
  v.stop();
  expect(released).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ buttons: 0, clientX: 310, clientY: 240 }));
});

it("reconnects a lost transport but leaves an ended session alone", async () => {
  const v = viewer();
  await Promise.resolve();
  v.clients[0]!.connect();
  v.clients[0]!.socket.drop();
  await vi.advanceTimersByTimeAsync(1000);
  expect(v.clients[1]!.socket.url).toBe(url);
  v.clients[1]!.connect();
  v.clients[1]!.socket.drop(1000, "Desktop session ended");
  await vi.runAllTimersAsync();
  expect(v.states).toEqual(["opening", "ready", "reconnecting", "ready", "ended"]);
  expect(v.clients).toHaveLength(2);
  v.stop();
});

it("bounds retries, reports the bridge's reason and cancels a hung handshake", async () => {
  const v = viewer();
  await vi.advanceTimersByTimeAsync(30000);
  expect(v.clients[0]!.disconnect).toHaveBeenCalledOnce();
  for (const delay of [1000, 2000, 4000]) {
    await vi.advanceTimersByTimeAsync(delay);
    v.clients.at(-1)!.socket.drop(1011, "No desktop socket");
  }
  await vi.runAllTimersAsync();
  expect(v.clients).toHaveLength(4);
  expect(v.display).toHaveBeenLastCalledWith({ state: "failed", message: "No desktop socket" });
  v.stop();
});
