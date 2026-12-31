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

function viewer() {
  const states: Display["state"][] = [];
  const clipboard = vi.fn();
  const release = vi.fn();
  class Client extends EventTarget {
    resizeSession = false;
    scaleViewport = false;
    disconnect = vi.fn(() => this.dispatchEvent(new Event("disconnect")));
    constructor(readonly target: HTMLElement, readonly socket: Socket, readonly options: { shared: boolean }) {
      super();
      clients.push(this);
      socket.addEventListener("close", this.disconnect);
    }
    connect() { this.dispatchEvent(new Event("connect")); }
    copy(text: string) { this.dispatchEvent(new CustomEvent("clipboard", { detail: { text } })); }
  }
  const clients: Client[] = [];
  let resize!: () => void;
  const disconnect = vi.fn();
  class Observer {
    constructor(changed: () => void) { resize = changed; }
    observe() {}
    disconnect = disconnect;
  }
  const win = { WebSocket: Socket, KeyboardEvent: Key, ResizeObserver: Observer, loadDesktopViewer: vi.fn(async () => ({ default: Client })) };
  const screen = Object.assign(new EventTarget(), { clientWidth: 1280, clientHeight: 800, ownerDocument: { defaultView: win } }) as unknown as HTMLElement;
  const display = vi.fn((d: Display) => { states.push(d.state); });
  const stop = attachDesktop(screen, url, { display, clipboard, release });
  const size = (w: number, h: number) => {
    Object.assign(screen, { clientWidth: w, clientHeight: h });
    resize();
  };
  return { states, clipboard, release, screen, stop, clients, display, disconnect, size };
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
  expect(client.resizeSession && client.scaleViewport).toBe(true);
  client.connect();
  v.size(170, 90);
  expect(client.resizeSession).toBe(false);
  expect(client.scaleViewport).toBe(true);
  v.size(950, 520);
  expect(client.resizeSession).toBe(true);
  client.copy("hello");
  expect(v.clipboard).toHaveBeenCalledExactlyOnceWith("hello");
  v.stop();
  client.copy("stale");
  expect(v.clipboard).toHaveBeenCalledOnce();
  expect(client.disconnect).toHaveBeenCalledOnce();
  expect(v.disconnect).toHaveBeenCalledOnce();
  expect(client.socket.close).toHaveBeenCalledOnce();
  await vi.runAllTimersAsync();
  expect(v.states).toEqual(["opening", "ready"]);
  expect(v.clients).toHaveLength(1);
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
