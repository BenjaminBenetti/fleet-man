import { expect, it, vi } from "vitest";
import { bindKeyboard } from "./keyboard";

function windowWithKeyboard() {
  const keyboard = { lock: vi.fn(async () => {}), unlock: vi.fn() };
  const win = Object.assign(new EventTarget(), { navigator: { keyboard } });
  const root = { requestFullscreen: vi.fn(async () => { doc.fullscreenElement = root; }) };
  const doc = Object.assign(new EventTarget(), {
    defaultView: win, documentElement: root, hasFocus: vi.fn(() => true),
    hidden: false, activeElement: null as object | null, fullscreenElement: null as object | null,
    exitFullscreen: vi.fn(async () => { doc.fullscreenElement = null; }),
  });
  function viewer() {
    const panel = { isConnected: true, requestFullscreen: vi.fn(async () => { doc.fullscreenElement = panel; }) };
    const canvas = {};
    const screen = Object.assign(new EventTarget(), {
      ownerDocument: doc, parentElement: panel, contains: (el: unknown) => el === canvas,
    }) as unknown as HTMLElement;
    const options = {
      focus: () => { doc.activeElement = canvas; }, active: vi.fn(() => true),
      changed: vi.fn(), denied: vi.fn(),
    };
    return { screen, panel, options, ...bindKeyboard(screen, options) };
  }
  return { keyboard, win, root, doc, viewer };
}

it("requests all host shortcuts only after entering HTML fullscreen, even in a split pane", async () => {
  const { viewer, keyboard, root, doc } = windowWithKeyboard();
  const v = viewer();
  v.options.focus();
  v.screen.dispatchEvent(new Event("focusin"));
  v.screen.dispatchEvent(Object.assign(new Event("mousedown"), { button: 0 }));
  expect(root.requestFullscreen).not.toHaveBeenCalled();
  expect(keyboard.lock).not.toHaveBeenCalled();
  await v.capture();
  await v.capture();
  expect(root.requestFullscreen).toHaveBeenCalledBefore(keyboard.lock);
  expect(keyboard.lock).toHaveBeenCalledExactlyOnceWith();
  expect(v.options.changed).toHaveBeenCalledExactlyOnceWith(true);
  v.release();
  expect(keyboard.unlock).toHaveBeenCalledOnce();
  expect(doc.exitFullscreen).toHaveBeenCalledOnce();
  expect(v.options.changed).toHaveBeenLastCalledWith(false);
});

it("keeps a fullscreen desktop on screen when releasing its keyboard", async () => {
  const { viewer, keyboard, root, doc } = windowWithKeyboard();
  const v = viewer();
  doc.fullscreenElement = v.panel;
  await v.capture();
  expect(root.requestFullscreen).not.toHaveBeenCalled();
  expect(keyboard.lock).toHaveBeenCalledOnce();
  v.release();
  expect(keyboard.unlock).toHaveBeenCalledOnce();
  expect(doc.exitFullscreen).not.toHaveBeenCalled();
});

it("finishes leaving windowed capture before entering full screen", async () => {
  const { viewer, doc, keyboard } = windowWithKeyboard();
  const v = viewer();
  await v.capture();
  await v.enterFullscreen();
  expect(doc.exitFullscreen).toHaveBeenCalledBefore(v.panel.requestFullscreen);
  expect(keyboard.lock).toHaveBeenCalledTimes(2);
  expect(doc.fullscreenElement).toBe(v.panel);
  v.release();
  expect(doc.exitFullscreen).toHaveBeenCalledOnce();
});

it("leaves Super and its chords to the host during ordinary typing focus", async () => {
  const v = windowWithKeyboard().viewer();
  const press = (code: string, metaKey = false) =>
    v.screen.dispatchEvent(Object.assign(new Event("keydown", { cancelable: true }), { code, metaKey }));
  v.options.focus();
  expect(press("KeyE")).toBe(true);
  expect(press("MetaLeft")).toBe(false);
  expect(press("MetaRight")).toBe(false);
  expect(press("KeyE", true)).toBe(false);
  await v.capture();
  expect(press("MetaLeft")).toBe(true);
  expect(press("KeyE", true)).toBe(true);
  v.release();
  expect(press("MetaLeft")).toBe(false);
});

it("survives the compositor's permission prompt but releases on real focus changes", async () => {
  const { viewer, keyboard, doc, win } = windowWithKeyboard();
  const v = viewer();
  await v.capture();
  doc.hasFocus.mockReturnValue(false);
  v.screen.dispatchEvent(new Event("focusout"));
  win.dispatchEvent(new Event("blur"));
  doc.hasFocus.mockReturnValue(true);
  win.dispatchEvent(new Event("focus"));
  expect(keyboard.unlock).not.toHaveBeenCalled();
  doc.activeElement = null;
  v.screen.dispatchEvent(new Event("focusout"));
  expect(keyboard.unlock).toHaveBeenCalledOnce();
});

it.each(["hidden", "pagehide", "fullscreen exit", "disconnect"])("clears the lock on %s", async (reason) => {
  const { viewer, keyboard, doc, win } = windowWithKeyboard();
  const v = viewer();
  await v.capture();
  if (reason === "hidden") {
    doc.hidden = true;
    doc.dispatchEvent(new Event("visibilitychange"));
  } else if (reason === "fullscreen exit") {
    doc.fullscreenElement = null;
    doc.dispatchEvent(new Event("fullscreenchange"));
  } else if (reason === "pagehide") win.dispatchEvent(new Event("pagehide"));
  else v.dispose();
  expect(keyboard.unlock).toHaveBeenCalledOnce();
  expect(v.options.changed).toHaveBeenLastCalledWith(false);
  v.dispose();
  await v.capture();
  expect(keyboard.lock).toHaveBeenCalledOnce();
});

it("waits for the previous panel to finish exiting before taking its place", async () => {
  const { viewer, keyboard, doc, root } = windowWithKeyboard();
  const first = viewer(), next = viewer();
  await first.capture();
  let finish!: () => void;
  doc.exitFullscreen.mockImplementationOnce(() => new Promise<void>((resolve) => {
    finish = () => {
      doc.fullscreenElement = null;
      doc.dispatchEvent(new Event("fullscreenchange"));
      resolve();
    };
  }));
  first.release();
  const pending = next.capture();
  expect(keyboard.lock).toHaveBeenCalledOnce();
  finish();
  await pending;
  expect(root.requestFullscreen).toHaveBeenCalledTimes(2);
  expect(next.options.changed).toHaveBeenCalledExactlyOnceWith(true);
});

it("does not let stale lock completion unlock another viewer", async () => {
  const { viewer, keyboard } = windowWithKeyboard();
  const first = viewer(), next = viewer();
  let finish!: () => void;
  keyboard.lock.mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve; }));
  const pending = first.capture();
  await Promise.resolve();
  first.dispose();
  await next.capture();
  finish();
  await pending;
  expect(first.options.changed).not.toHaveBeenCalledWith(true);
  expect(next.options.changed).toHaveBeenCalledExactlyOnceWith(true);
  expect(keyboard.unlock).toHaveBeenCalledOnce();
});

it("cleans up after a pending fullscreen request outlives its viewer", async () => {
  const { viewer, keyboard, doc, root } = windowWithKeyboard();
  const v = viewer();
  let finish!: () => void;
  root.requestFullscreen.mockImplementationOnce(() => new Promise<void>((resolve) => {
    finish = () => { doc.fullscreenElement = root; resolve(); };
  }));
  const pending = v.capture();
  v.dispose();
  finish();
  await pending;
  expect(doc.exitFullscreen).toHaveBeenCalledOnce();
  expect(keyboard.lock).not.toHaveBeenCalled();
});

it("retains normal input and allows another try after a rejected lock", async () => {
  const { viewer, keyboard, doc } = windowWithKeyboard();
  const v = viewer();
  keyboard.lock.mockRejectedValueOnce(new Error("denied"));
  await v.capture();
  expect(v.options.denied).toHaveBeenCalledOnce();
  expect(v.options.changed).not.toHaveBeenCalledWith(true);
  expect(v.screen.contains(doc.activeElement as Node)).toBe(true);
  expect(doc.fullscreenElement).toBeNull();
  await v.capture();
  expect(v.options.changed).toHaveBeenLastCalledWith(true);
});
