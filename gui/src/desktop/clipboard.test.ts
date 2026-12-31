import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { BridgeError } from "../api/client";
import { desktopClipboard } from "./clipboard";

function viewer(platform: "linux" | "darwin" = "linux", document?: object) {
  // Call the capture listener directly so trusted shortcuts and synthetic
  // replay can be distinguished without allowing untrusted DOM events.
  const handlers = new Map<string, (e: KeyboardEvent) => void>();
  const panel = {
    addEventListener: (name: string, fn: (e: KeyboardEvent) => void) => handlers.set(name, fn),
    removeEventListener: (name: string) => handlers.delete(name),
  };
  const replay = vi.fn();
  const target = { dispatchEvent: (e: KeyboardEvent) => replay(e.type, e.code) };
  class Key {
    constructor(readonly type: string, init: KeyboardEventInit) { Object.assign(this, { code: init.code }); }
  }
  const win = Object.assign(new EventTarget(), { KeyboardEvent: Key });
  const doc = Object.assign(document ?? {}, { defaultView: win, hasFocus: vi.fn(() => true), activeElement: target });
  const screen = Object.assign(new EventTarget(), {
    parentElement: panel, ownerDocument: doc, isConnected: true, contains: (node: unknown) => node === target,
  });
  const local = {
    init: { platform, ws: "", nativeFrame: false, home: "", electron: "" },
    readClipboard: vi.fn(async () => "café 茶"), writeClipboard: vi.fn(async (_: string) => {}),
  };
  const client = { focus: vi.fn(), sendKey: vi.fn(), clipboardPasteFrom: vi.fn() };
  const request = vi.fn<Parameters<typeof desktopClipboard>[1]["request"]>(async () => ({ text: "guest" }));
  const selection = { current: { text: "previous" } };
  const active = vi.fn(() => true);
  const busy = vi.fn();
  const notify = vi.fn();
  const controls = desktopClipboard(screen as unknown as HTMLElement, {
    local, client, selection, request, active, busy, notify,
  });
  const key = (key: string, overrides: object = {}, type = "keydown") => {
    const preventDefault = vi.fn();
    handlers.get(type)?.({
      type, target, key, code: key.length === 1 ? "Key" + key.toUpperCase() : key, isTrusted: true,
      ctrlKey: platform !== "darwin", metaKey: platform === "darwin", preventDefault, stopPropagation() {}, ...overrides,
    } as unknown as KeyboardEvent);
    return preventDefault.mock.calls.length > 0;
  };
  return { key, screen, doc, win, active, client, local, request, replay, selection, busy, notify, controls };
}

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

it("limits clipboard access to shortcuts in the active, focused screen", async () => {
  const v = viewer();
  for (const props of [
    { isTrusted: false }, { target: {} }, { altKey: true }, { defaultPrevented: true },
    { isComposing: true }, { ctrlKey: false }, { ctrlKey: false, metaKey: true },
  ]) expect(v.key("v", props)).toBe(false);
  v.active.mockReturnValueOnce(false);
  expect(v.key("v")).toBe(false);
  v.doc.hasFocus.mockReturnValueOnce(false);
  expect(v.key("c")).toBe(false);
  v.selection.current = { text: "unsolicited" };
  v.controls.dispose();
  expect(v.key("v")).toBe(false);
  await vi.runAllTimersAsync();
  expect(v.request).not.toHaveBeenCalled();
  expect(v.local.writeClipboard).not.toHaveBeenCalled();
  expect(v.local.readClipboard).not.toHaveBeenCalled();
});

it("delivers Ctrl+C as an interrupt and never copies a stale selection", async () => {
  const v = viewer();
  v.key("c");
  await vi.runAllTimersAsync();
  expect(v.replay.mock.calls).toEqual([["keydown", "KeyC"], ["keyup", "KeyC"]]);
  expect(v.local.writeClipboard).not.toHaveBeenCalled();
  expect(v.notify).not.toHaveBeenCalled();
});

it("still delivers the interrupt when the helper does not respond", async () => {
  const v = viewer();
  v.request.mockImplementationOnce(() => new Promise(() => {}));
  v.key("c");
  await vi.advanceTimersByTimeAsync(1200);
  expect(v.replay).toHaveBeenCalledWith("keydown", "KeyC");
  await vi.runAllTimersAsync();
  expect(v.local.writeClipboard).not.toHaveBeenCalled();
});

it("does not delay a second interrupt behind a stalled selection read", async () => {
  const v = viewer();
  v.request.mockResolvedValueOnce({ text: "before" }).mockImplementationOnce(() => new Promise(() => {}));
  v.key("c");
  await vi.advanceTimersByTimeAsync(70);
  v.key("c");
  await vi.advanceTimersByTimeAsync(1);
  expect(v.replay).toHaveBeenCalledTimes(4);
  expect(v.local.writeClipboard).not.toHaveBeenCalled();
});

it("keeps a cut selection with identical contents local for an immediate paste", async () => {
  const v = viewer();
  v.key("x");
  v.key("v");
  await vi.runAllTimersAsync();
  expect(v.local.readClipboard).not.toHaveBeenCalled();
  expect(v.local.writeClipboard).not.toHaveBeenCalled();
  expect(v.replay).toHaveBeenCalledWith("keydown", "KeyV");
  v.key("v");
  await vi.runAllTimersAsync();
  expect(v.request).toHaveBeenLastCalledWith("set", "café 茶");
});

it("discards a queued Enter on failed paste but still releases Ctrl", async () => {
  const v = viewer();
  v.request.mockRejectedValueOnce(new Error("unavailable"));
  v.key("Control", { code: "ControlLeft" });
  v.key("v");
  v.key("Control", { code: "ControlLeft", ctrlKey: false }, "keyup");
  v.key("Enter", { ctrlKey: false });
  await vi.runAllTimersAsync();
  expect(v.replay.mock.calls).toEqual([["keyup", "ControlLeft"]]);
  expect(v.notify).toHaveBeenCalledWith("error", expect.any(String));
  expect(v.key("Enter", { ctrlKey: false })).toBe(false);
});

it("sends missing modifiers when the user clicked into the desktop while holding them", async () => {
  const v = viewer();
  v.key("V", { shiftKey: true });
  await vi.runAllTimersAsync();
  expect(v.client.sendKey.mock.calls).toEqual([
    [0xffe3, "ControlLeft", true], [0xffe1, "ShiftLeft", true],
    [0xffe1, "ShiftLeft", false], [0xffe3, "ControlLeft", false],
  ]);
  v.client.sendKey.mockClear();
  v.key("Control", { code: "ControlRight" });
  v.key("v");
  await vi.runAllTimersAsync();
  expect(v.client.sendKey).not.toHaveBeenCalled();
});

it("does not send a stale host clipboard to a second panel after an interrupted copy", async () => {
  const first = viewer();
  first.key("c");
  await vi.advanceTimersByTimeAsync(5);
  first.screen.dispatchEvent(new Event("focusout"));
  const second = viewer("linux", first.doc);
  second.key("v");
  await vi.runAllTimersAsync();
  expect(second.local.readClipboard).not.toHaveBeenCalled();
  expect(second.replay).not.toHaveBeenCalled();
  expect(second.notify).toHaveBeenCalledWith("info", expect.stringContaining("interrupted"));
  second.key("v");
  await vi.runAllTimersAsync();
  expect(second.request).toHaveBeenCalledWith("set", "café 茶");
});

it("serializes cut, immediate paste, and Enter across two clipboard exchanges", async () => {
  const v = viewer();
  let host = "unrelated";
  v.local.readClipboard.mockImplementation(async () => host);
  v.local.writeClipboard.mockImplementation(async text => { host = text; });
  v.request.mockResolvedValueOnce({ text: "before" }).mockResolvedValueOnce({ text: "茶" });
  v.key("x");
  v.key("v");
  v.key("Enter", { ctrlKey: false });
  await vi.advanceTimersByTimeAsync(50);
  expect(v.local.writeClipboard).toHaveBeenCalledWith("茶");
  expect(v.request).toHaveBeenLastCalledWith("set", "茶");
  expect(v.replay.mock.calls).toEqual([["keydown", "KeyX"], ["keyup", "KeyX"], ["keydown", "KeyV"], ["keyup", "KeyV"]]);
  await vi.advanceTimersByTimeAsync(21);
  expect(v.replay).toHaveBeenLastCalledWith("keydown", "Enter");
});

it("accepts repeated clipboard contents only after a fresh guest announcement", async () => {
  const v = viewer();
  v.request.mockResolvedValue({ rfb: true });
  v.key("C", { shiftKey: true });
  await vi.advanceTimersByTimeAsync(5);
  v.selection.current = { text: "previous" };
  await vi.runAllTimersAsync();
  expect(v.local.writeClipboard).toHaveBeenCalledExactlyOnceWith("previous");
});

it("copies identical Wayland text when a new offer arrived without an RFB announcement", async () => {
  const v = viewer();
  v.request.mockResolvedValueOnce({ text: "guest" }).mockResolvedValueOnce({ text: "guest", changed: true });
  v.key("c");
  await vi.runAllTimersAsync();
  expect(v.request.mock.calls).toEqual([["before-copy", ""], ["get", ""]]);
  expect(v.local.writeClipboard).toHaveBeenCalledExactlyOnceWith("guest");
});

it("abandons a delayed paste on loss of focus and leaves capture controls responsive", async () => {
  const v = viewer();
  let finish!: () => void;
  v.request.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve({ rfb: true }); }));
  v.key("v");
  await vi.advanceTimersByTimeAsync(5);
  expect(v.key("Escape", { ctrlKey: false })).toBe(false);
  expect(v.key("g", { altKey: true })).toBe(false);
  expect(v.key("m", { altKey: true })).toBe(false);
  v.key("Enter", { ctrlKey: false });
  v.screen.dispatchEvent(new Event("focusout"));
  finish();
  await vi.runAllTimersAsync();
  expect(v.client.clipboardPasteFrom).not.toHaveBeenCalled();
  expect(v.replay).not.toHaveBeenCalled();
});

it("discards a delayed guest copy when the window loses focus", async () => {
  const v = viewer();
  v.request.mockResolvedValueOnce({ text: "before" });
  v.key("c");
  await vi.advanceTimersByTimeAsync(5);
  v.win.dispatchEvent(new Event("blur"));
  await vi.runAllTimersAsync();
  expect(v.local.writeClipboard).not.toHaveBeenCalled();
});

it("maps Command+Shift+V to Ctrl+Shift+V and releases both modifiers", async () => {
  const v = viewer("darwin");
  v.request.mockResolvedValue({ rfb: true });
  v.key("V", { shiftKey: true });
  await vi.runAllTimersAsync();
  expect(v.client.clipboardPasteFrom).toHaveBeenCalledWith("café 茶");
  expect(v.client.sendKey.mock.calls).toEqual([
    [0xffe3, "ControlLeft", true], [0xffe1, "ShiftLeft", true], [118, "KeyV"],
    [0xffe1, "ShiftLeft", false], [0xffe3, "ControlLeft", false],
  ]);
});

it("allows guest-only paste for a non-text host selection and rejects oversized text", async () => {
  const v = viewer();
  v.local.readClipboard.mockResolvedValueOnce("").mockResolvedValueOnce("茶".repeat(90000));
  v.key("v");
  await vi.runAllTimersAsync();
  expect(v.replay).toHaveBeenCalledTimes(2);
  v.key("v");
  await vi.runAllTimersAsync();
  expect(v.notify).toHaveBeenCalledWith("error", expect.stringContaining("256 KiB"));
  expect(v.request).not.toHaveBeenCalled();
  expect(v.replay).toHaveBeenCalledTimes(2);
});

it("handles explicit transfers and helper failure without leaving the controls busy", async () => {
  const v = viewer();
  await v.controls.transfer("get");
  expect(v.local.writeClipboard).toHaveBeenCalledWith("guest");
  expect(v.client.focus).toHaveBeenCalledOnce();
  v.request.mockRejectedValueOnce(new BridgeError("Unavailable", "Instance stopped"));
  await v.controls.transfer("set");
  expect(v.notify).toHaveBeenCalledWith("error", "Instance stopped");
  expect(v.busy.mock.calls).toEqual([["get"], [], ["set"], []]);
  expect(v.replay).not.toHaveBeenCalled();
});
