import type { DragEvent } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import type { Directory, FileEntry } from "../lib/files";
import { prepareOnDrag, trackDrag, type FileDrag } from "./fileDrag";

const { discardStage, notify } = vi.hoisted(() => ({ discardStage: vi.fn(), notify: vi.fn() }));
vi.mock("../api/host", () => ({ host: { discardStage } }));
vi.mock("../api/client", () => ({ errorText: String }));
vi.mock("../store/ui", () => ({ notify }));
vi.mock("../ui/overlay", () => ({ confirm: vi.fn() }));

const file: FileEntry = { name: "report", kind: "file", size: 1024, time: 0 };
const folder: Directory = { dir: "/src", workspace: "/src", entries: [file] };
const staged = {
  target: { fleet: "alpha", instance: "one", gen: 1 },
  paths: ["/src/report"], dir: "/private", local: ["/private/report"],
};

// Positions 1 and 2 are the selection and a sibling folder. Position 3 is
// outside the panel. Each gesture owns a window, as a pop-out does.
function gesture(eager = true, previous?: FileDrag, listing = folder, paths = staged.paths) {
  const dragFiles = vi.fn();
  const win = Object.assign(new EventTarget(), { AbortController, fleetHost: { dragFiles } });
  const sibling = { closest: (s: string) => s === "[data-file-dir]" ? { dataset: { fileDir: "/src/dest" } } : null };
  const selected = { closest: () => selected };
  const ghost = { style: {}, remove: vi.fn() };
  let held: number | undefined;
  let focused = true;
  const panel = {
    isConnected: true,
    contains: Boolean,
    setPointerCapture(id: number) { held = id; },
    hasPointerCapture(id: number) { return held === id; },
    releasePointerCapture() { held = undefined; },
    ownerDocument: {
      defaultView: win, createElement: () => ghost, body: { append: vi.fn() },
      hasFocus: () => focused,
      elementFromPoint: (x: number) => [null, selected, sibling][x],
    },
  } as unknown as HTMLElement;
  const e = { preventDefault: vi.fn(), stopPropagation: vi.fn(), clientX: 1, clientY: 0 } as unknown as DragEvent;
  let resolve!: (selection: typeof staged) => void;
  const promise = new Promise<typeof staged>((done) => { resolve = done; });
  const prepare = vi.fn(() => promise);
  const drop = vi.fn();
  const drag = trackDrag(e, panel, { folder: listing, paths, eager, pointerId: 7, over: vi.fn(), drop, prepare }, previous);
  function send(type: string, x: number, pointerId = 7) {
    if (type === "blur") focused = false;
    win.dispatchEvent(Object.assign(new Event(type), { pointerId, buttons: 1, clientX: x, clientY: 0, key: "Escape" }));
  }
  async function finish() {
    resolve(staged);
    await promise;
  }
  return { send, finish, prepare, dragFiles, drop, drag, ghost, panel };
}

beforeEach(() => vi.clearAllMocks());

it("bounds speculative downloads by count and total size, skipping links and folders", () => {
  expect(prepareOnDrag([file, file])).toBe(true);
  expect(prepareOnDrag([{ ...file, size: 16 * 1024 * 1024 }, file])).toBe(false);
  expect(prepareOnDrag(Array(100).fill(file))).toBe(false);
  expect(prepareOnDrag([file, { ...file, link: true }])).toBe(false);
  expect(prepareOnDrag([file, { ...file, kind: "folder" }])).toBe(false);
});

it("hands off to the originating desktop window before the pointer leaves", async () => {
  const g = gesture();
  expect(g.prepare).toHaveBeenCalledOnce();
  await g.finish();
  expect(g.dragFiles).toHaveBeenCalledExactlyOnceWith(staged.local);
  expect(notify).not.toHaveBeenCalled();
  expect(g.ghost.remove).toHaveBeenCalledOnce();
  g.send("pointermove", 3);
  g.send("pointerup", 2);
  expect(g.prepare).toHaveBeenCalledOnce();
  expect(g.drop).not.toHaveBeenCalled();
});

it("keeps a folder drag inside the instance without preparing local files", () => {
  const g = gesture(false);
  g.send("pointermove", 2);
  g.send("pointerup", 2);
  expect(g.drop).toHaveBeenCalledExactlyOnceWith("/src/dest");
  expect(g.prepare).not.toHaveBeenCalled();
});

it("reuses a slow download only after an early release outside", async () => {
  const g = gesture(false);
  g.send("pointermove", 3);
  g.send("pointerup", 3);
  await g.finish();
  expect(g.prepare).toHaveBeenCalledOnce();
  expect(g.dragFiles).not.toHaveBeenCalled();
  expect(notify).toHaveBeenCalledWith("info", expect.stringContaining("again"));
  expect(discardStage).not.toHaveBeenCalled();
  const retry = gesture(false, g.drag);
  await Promise.resolve();
  expect(retry.prepare).not.toHaveBeenCalled();
  expect(retry.dragFiles).toHaveBeenCalledExactlyOnceWith(staged.local);
});

it("hands an in-flight download to the newest drag, even if it started outside the panel", async () => {
  const first = gesture(false);
  first.send("pointermove", 3);
  first.send("pointerup", 3);
  const retry = gesture(false, first.drag);
  retry.send("pointermove", 3);
  await first.finish();
  expect(first.dragFiles).not.toHaveBeenCalled();
  expect(retry.prepare).not.toHaveBeenCalled();
  expect(retry.dragFiles).toHaveBeenCalledExactlyOnceWith(staged.local);
  expect(notify).toHaveBeenCalledOnce();
  expect(notify).toHaveBeenCalledWith("info", expect.stringContaining("Move"));
  expect(discardStage).not.toHaveBeenCalled();
});

it("discards a cancelled retry only once", async () => {
  const first = gesture();
  first.send("pointerup", 3);
  const retry = gesture(false, first.drag);
  retry.send("keydown", 3);
  await first.finish();
  expect(notify).not.toHaveBeenCalled();
  expect(discardStage).toHaveBeenCalledExactlyOnceWith(staged.dir);
  expect(first.dragFiles).not.toHaveBeenCalled();
  expect(retry.dragFiles).not.toHaveBeenCalled();
});

it("never reuses a download across refreshed listings, changed selections or expired retries", async () => {
  const g = gesture();
  await g.finish();
  expect(gesture(true, g.drag, { ...folder }).prepare).toHaveBeenCalledOnce();
  expect(gesture(true, g.drag, folder, ["/src/different"]).prepare).toHaveBeenCalledOnce();
  vi.useFakeTimers();
  try {
    vi.advanceTimersByTime(31000);
    expect(gesture(true, g.drag).prepare).toHaveBeenCalledOnce();
  } finally {
    vi.useRealTimers();
  }
});

it("keeps the original pointer through an app switch until handoff", async () => {
  const g = gesture();
  expect(g.panel.hasPointerCapture(7)).toBe(true);
  g.send("blur", 1);
  g.send("pointerup", 2, 8);
  g.send("pointercancel", 2, 8);
  await g.finish();
  expect(g.drop).not.toHaveBeenCalled();
  expect(g.panel.hasPointerCapture(7)).toBe(false);
  expect(g.dragFiles).toHaveBeenCalledExactlyOnceWith(staged.local);
});

it("prepares a folder on app switch and ignores the Fleet folder behind the destination", async () => {
  const g = gesture(false);
  g.send("blur", 1);
  expect(g.prepare).toHaveBeenCalledOnce();
  g.send("pointerup", 2);
  await g.finish();
  expect(g.drop).not.toHaveBeenCalled();
  expect(g.dragFiles).not.toHaveBeenCalled();
  expect(notify).toHaveBeenCalledWith("info", expect.stringContaining("again"));
});

it.each(["keydown", "blur", "pointerup", "pointercancel", "lostpointercapture"])("discards a pending download on %s inside the panel", async (type) => {
  const g = gesture();
  if (type === "blur") g.panel.releasePointerCapture(7);
  g.send(type, 2);
  await g.finish();
  expect(g.panel.hasPointerCapture(7)).toBe(false);
  expect(g.dragFiles).not.toHaveBeenCalled();
  expect(g.drag.download).toBeUndefined();
  expect(discardStage).toHaveBeenCalledExactlyOnceWith(staged.dir);
  expect(g.drop).toHaveBeenCalledTimes(type === "pointerup" ? 1 : 0);
});
