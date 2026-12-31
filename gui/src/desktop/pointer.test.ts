import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { bindPointer } from "./pointer";

const url = "ws://127.0.0.1/desktop?token=private&fleet=studio&instance=atlas&id=abc&gen=3";

function viewer(nativeScroll = false) {
  class Mouse extends Event {
    constructor(type: string, init: MouseEventInit) {
      super(type, { cancelable: true });
      Object.assign(this, { clientX: init.clientX, clientY: init.clientY });
    }
  }
  class Wheel extends Mouse {
    constructor(type: string, init: WheelEventInit) {
      super(type, init);
      Object.assign(this, { deltaMode: init.deltaMode, deltaX: init.deltaX, deltaY: init.deltaY });
    }
  }
  class Socket extends EventTarget {
    static OPEN = 1;
    readyState = 1;
    frames: number[][] = [];
    close = vi.fn();
    constructor(readonly url: string) {
      super();
      sockets.push(this);
    }
    send(data: ArrayBuffer) {
      expect(data.byteLength).toBe(6);
      const view = new DataView(data);
      this.frames.push([view.getInt16(0), view.getInt16(2), view.getUint16(4)]);
    }
    ready(value = 1) {
      this.dispatchEvent(new MessageEvent("message", { data: Uint8Array.of(value).buffer }));
    }
  }
  const sockets: Socket[] = [];
  const win = Object.assign(new EventTarget(), { WebSocket: Socket, MouseEvent: Mouse, WheelEvent: Wheel });
  const canvas = Object.assign(new EventTarget(), { focus: vi.fn(), blur: vi.fn() });
  const doc = Object.assign(new EventTarget(), {
    defaultView: win, activeElement: canvas, hidden: false,
    hasFocus: vi.fn(() => true),
    pointerLockElement: null as HTMLElement | null,
    exitPointerLock: vi.fn(() => { doc.pointerLockElement = null; }),
  });
  const request = vi.fn(async () => {});
  const attributes = new Set<string>();
  const screen = Object.assign(canvas, {
    ownerDocument: doc, isConnected: true, requestPointerLock: request,
    querySelector: () => canvas, contains: (el: unknown) => el === canvas,
    setAttribute: (name: string) => attributes.add(name),
    removeAttribute: (name: string) => attributes.delete(name),
    hasAttribute: (name: string) => attributes.has(name),
  }) as unknown as HTMLElement;
  const options = { nativeScroll, active: vi.fn(() => true), changed: vi.fn(), error: vi.fn() };
  const controls = bindPointer(screen, url, options);
  const acquired = () => {
    doc.pointerLockElement = screen;
    doc.dispatchEvent(new Event("pointerlockchange"));
  };
  const lock = () => {
    controls.toggle();
    acquired();
    return sockets.at(-1)!;
  };
  const event = (name: string, init: object = {}) =>
    screen.dispatchEvent(Object.assign(new Event(name, { cancelable: true }), init));
  const move = (movementX: number, movementY: number) => event("mousemove", { movementX, movementY });
  const wheel = (deltaY: number) => event("wheel", { deltaX: 0, deltaY, deltaMode: 0, clientX: 246, clientY: 135 });
  return { controls, options, screen, canvas, sockets, doc, win, request, lock, acquired, event, move, wheel };
}

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

it("opens the authenticated pointer channel only after lock and waits for helper readiness", () => {
  const v = viewer();
  v.controls.toggle();
  expect(v.sockets).toHaveLength(0);
  v.acquired();
  const socket = v.sockets[0]!;
  expect(socket.url).toBe(url + "&channel=pointer");
  expect(v.options.changed).toHaveBeenCalledWith(true);
  expect(v.move(21, -19)).toBe(false);
  v.move(-2, 7);
  v.event("mousedown", { buttons: 1 });
  v.move(-12, 30);
  v.event("mouseup", { buttons: 0 });
  expect(socket.frames).toEqual([]);
  socket.ready();
  expect(socket.frames).toEqual([[19, -12, 0], [0, 0, 1], [-12, 30, 1], [0, 0, 0]]);
  v.move(-70000, 72000);
  expect(socket.frames.at(-1)).toEqual([-32768, 32767, 0]);
  v.controls.dispose();
});

it("keeps absolute mouse and wheel events out of noVNC, including multi-button drags", () => {
  const v = viewer();
  expect(v.move(20, 30)).toBe(true);
  const socket = v.lock();
  socket.ready();
  expect(v.event("mousedown", { buttons: 2 })).toBe(false);
  v.event("mousedown", { buttons: 6 });
  v.event("mousedown", { buttons: 31 });
  v.move(-4, 17);
  v.event("mouseup", { buttons: 1 });
  expect(v.event("wheel", { deltaX: 0, deltaY: -32, deltaMode: 0 })).toBe(false);
  v.event("wheel", { deltaX: 0, deltaY: -20, deltaMode: 0 });
  v.event("wheel", { deltaX: 3, deltaY: 0, deltaMode: 1 });
  v.event("mouseup", { buttons: 0 });
  expect(v.event("contextmenu")).toBe(false);
  expect(v.event("auxclick")).toBe(false);
  expect(socket.frames).toEqual([
    [0, 0, 4], [0, 0, 6], [0, 0, 391], [-4, 17, 391], [0, 0, 1],
    [0, 0, 9], [0, 0, 1], [0, 0, 65], [0, 0, 1], [0, 0, 0],
  ]);
  v.controls.dispose();
});

it.each(["Escape", "unlock", "focusout", "blur", "hidden", "toggle", "dispose"])(
  "releases held buttons and modifiers on %s and lets the guest close first", (reason) => {
    const v = viewer();
    const socket = v.lock();
    socket.ready();
    v.event("mousedown", { buttons: 1 });
    vi.advanceTimersByTime(10000);
    if (reason === "Escape") expect(v.event("keydown", { key: "Escape" })).toBe(false);
    if (reason === "focusout") v.event("focusout");
    if (reason === "blur") v.win.dispatchEvent(new Event("blur"));
    if (reason === "hidden") {
      v.doc.hidden = true;
      v.doc.dispatchEvent(new Event("visibilitychange"));
    }
    if (reason === "unlock") {
      v.doc.pointerLockElement = null;
      v.doc.dispatchEvent(new Event("pointerlockchange"));
    }
    if (reason === "toggle") v.controls.toggle();
    if (reason === "dispose") v.controls.dispose();
    expect(v.canvas.blur).toHaveBeenCalledTimes(reason === "Escape" ? 0 : 1);
    expect(v.doc.pointerLockElement).toBeNull();
    expect(v.options.changed).toHaveBeenLastCalledWith(false);
    expect(socket.frames).toEqual([[0, 0, 1], [0, 0, 1], [0, 0, 0], [0, 0, 65535]]);
    expect(socket.close).not.toHaveBeenCalled();
    socket.dispatchEvent(new Event("close"));
    vi.advanceTimersByTime(30000);
    expect(socket.close).not.toHaveBeenCalled();
    expect(v.options.error).not.toHaveBeenCalled();
    v.controls.dispose();
  },
);

it("suppresses the cursor restoration jump and resumes absolute input at the next click", () => {
  const v = viewer();
  const socket = v.lock();
  socket.ready();
  v.controls.release();
  expect(v.screen.hasAttribute("data-pointer-paused")).toBe(true);
  expect(v.move(0, 0)).toBe(false);
  expect(v.event("mouseup", { buttons: 0 })).toBe(false);
  expect(v.event("mousedown", { buttons: 1 })).toBe(true);
  expect(v.screen.hasAttribute("data-pointer-paused")).toBe(false);
  expect(v.move(1, 1)).toBe(true);
  vi.advanceTimersByTime(1000);
  expect(socket.close).toHaveBeenCalledOnce();
  v.controls.dispose();
});

it.each(["timeout", "closed", "invalid", "inactive"])("returns local control when the stream is %s", (failure) => {
  const v = viewer();
  const socket = v.lock();
  v.move(80, 20);
  if (failure === "closed") socket.dispatchEvent(new Event("close"));
  if (failure === "invalid") socket.ready(0);
  if (failure === "inactive") v.options.active.mockReturnValue(false);
  if (failure === "timeout") vi.advanceTimersByTime(10000);
  socket.ready();
  expect(socket.frames).toEqual([]);
  expect(v.doc.pointerLockElement).toBeNull();
  expect(v.options.error).toHaveBeenCalledTimes(failure === "inactive" ? 0 : 1);
  v.controls.dispose();
});

it("does not leak private connection details on permission denial or reclaim a disposed panel", async () => {
  const v = viewer();
  v.request.mockRejectedValueOnce(new Error(url));
  v.controls.toggle();
  await Promise.resolve();
  expect(v.options.error).toHaveBeenCalledOnce();
  expect(v.options.error.mock.calls[0]![0]).not.toContain("private");
  v.controls.toggle();
  v.controls.dispose();
  v.acquired();
  await Promise.resolve();
  expect(v.doc.pointerLockElement).toBeNull();
  expect(v.sockets).toHaveLength(0);
});

it("reports when an older GNOME session needs replacing and hides unrelated helper errors", () => {
  const v = viewer();
  const reason = "GNOME mouse capture requires a new desktop session";
  v.lock().dispatchEvent(Object.assign(new Event("close"), { reason }));
  expect(v.options.error).toHaveBeenCalledWith(reason);
  v.lock().dispatchEvent(Object.assign(new Event("close"), { reason: url }));
  expect(v.options.error.mock.calls[1]![0]).not.toContain("private");
  v.controls.dispose();
});

it("keeps ordinary desktop scrolling on noVNC by default", () => {
  const v = viewer();
  expect(v.wheel(-100)).toBe(true);
  expect(v.sockets).toHaveLength(0);
  v.controls.dispose();
});

it("positions the pointer first and sends Hyprland wheel ticks without taking mouse capture", () => {
  const v = viewer(true);
  const moved = vi.fn();
  v.screen.addEventListener("mousemove", moved);
  expect(v.sockets).toHaveLength(0);
  expect(v.wheel(-100)).toBe(false);
  expect(moved).toHaveBeenCalledWith(expect.objectContaining({ clientX: 246, clientY: 135 }));
  const socket = v.sockets[0]!;
  socket.ready();
  expect(socket.frames).toEqual([]);
  vi.advanceTimersByTime(20);
  v.wheel(100);
  vi.advanceTimersByTime(20);
  expect(socket.frames).toEqual([[0, 0, 8], [0, 0, 0], [0, 0, 16], [0, 0, 0]]);
  expect(v.request).not.toHaveBeenCalled();
  expect(v.options.changed).not.toHaveBeenCalled();
  expect(v.event("keydown", { key: "Escape" })).toBe(true);
  expect(v.move(10, 10)).toBe(true);
  v.lock();
  expect(v.sockets).toHaveLength(1);
  vi.advanceTimersByTime(16000);
  v.move(10, 10);
  expect(socket.frames.at(-1)).toEqual([10, 10, 0]);
  v.controls.dispose();
});

it("closes an idle scroll-only helper and starts another on demand without blurring the desktop", () => {
  const v = viewer(true);
  v.wheel(-100);
  const socket = v.sockets[0]!;
  socket.ready();
  vi.advanceTimersByTime(11000);
  v.wheel(100);
  vi.advanceTimersByTime(6000);
  expect(socket.frames.at(-1)).toEqual([0, 0, 0]);
  vi.advanceTimersByTime(9000);
  expect(socket.frames.at(-1)).toEqual([0, 0, 65535]);
  expect(v.canvas.blur).not.toHaveBeenCalled();
  expect(v.options.changed).not.toHaveBeenCalled();
  v.wheel(-100);
  expect(v.sockets).toHaveLength(2);
  v.controls.dispose();
});

it("falls back to noVNC with the first wheel event if the helper lacks native scrolling", () => {
  const v = viewer(true);
  const fallback = vi.fn();
  v.screen.addEventListener("wheel", (e) => { if (!e.defaultPrevented) fallback(e.deltaY); });
  v.wheel(-100);
  v.sockets[0]!.dispatchEvent(new Event("close"));
  expect(fallback).toHaveBeenCalledExactlyOnceWith(-100);
  expect(v.wheel(100)).toBe(true);
  expect(v.sockets).toHaveLength(1);
  expect(v.options.error).not.toHaveBeenCalled();
  v.controls.dispose();
});

it("drops pending native scrolls when focus leaves and does not release someone else's pointer", () => {
  const v = viewer(true);
  v.wheel(-100);
  const socket = v.sockets[0]!;
  v.event("focusout");
  socket.ready();
  vi.advanceTimersByTime(10000);
  expect(socket.frames).toEqual([]);
  expect(socket.close).toHaveBeenCalledOnce();
  expect(v.canvas.blur).not.toHaveBeenCalled();
  expect(v.doc.exitPointerLock).not.toHaveBeenCalled();
  v.options.active.mockReturnValue(false);
  expect(v.wheel(-100)).toBe(false);
  expect(v.sockets).toHaveLength(1);
  v.controls.dispose();
});
