import type { DragEvent } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import type { FileEntry } from "../lib/files";
import { prepareOnDrag, trackDrag } from "./fileDrag";

const { discardStage, notify } = vi.hoisted(() => ({ discardStage: vi.fn(), notify: vi.fn() }));
vi.mock("../api/host", () => ({ host: { discardStage } }));
vi.mock("../api/client", () => ({ errorText: String }));
vi.mock("../store/ui", () => ({ notify }));
vi.mock("../ui/overlay", () => ({ confirm: vi.fn() }));

const file: FileEntry = { name: "report", kind: "file", size: 1024, time: 0 };
const staged = {
  target: { fleet: "alpha", instance: "one", gen: 1 },
  paths: ["/src/report"], dir: "/private", local: ["/private/report"],
};

// Positions 1 and 2 are the selection and a sibling folder. Position 3 is
// outside the panel. Each gesture owns a window, as a pop-out does.
function gesture(eager = true) {
  const dragFiles = vi.fn();
  const win = Object.assign(new EventTarget(), { AbortController, fleetHost: { dragFiles } });
  const folder = { closest: (s: string) => s === "[data-file-dir]" ? { dataset: { fileDir: "/src/dest" } } : null };
  const selected = { closest: () => selected };
  const ghost = { style: {}, remove: vi.fn() };
  const panel = {
    isConnected: true,
    contains: Boolean,
    ownerDocument: {
      defaultView: win, createElement: () => ghost, body: { append: vi.fn() },
      elementFromPoint: (x: number) => [null, selected, folder][x],
    },
  } as unknown as HTMLElement;
  const e = { preventDefault: vi.fn(), stopPropagation: vi.fn(), clientX: 1, clientY: 0 } as unknown as DragEvent;
  let resolve!: (selection: typeof staged) => void;
  const promise = new Promise<typeof staged>((done) => { resolve = done; });
  const prepare = vi.fn(() => promise);
  const remember = vi.fn();
  const drop = vi.fn();
  trackDrag(e, panel, { paths: staged.paths, eager, over: vi.fn(), drop, prepare, remember });
  function mouse(type: string, x: number) {
    win.dispatchEvent(Object.assign(new Event(type), { buttons: 1, clientX: x, clientY: 0, key: "Escape" }));
  }
  async function finish() {
    resolve(staged);
    await promise;
  }
  return { mouse, finish, prepare, dragFiles, drop, remember, ghost };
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
  expect(g.ghost.remove).toHaveBeenCalledOnce();
  g.mouse("mousemove", 3);
  g.mouse("mouseup", 2);
  expect(g.prepare).toHaveBeenCalledOnce();
  expect(g.drop).not.toHaveBeenCalled();
});

it("keeps a folder drag inside the instance without preparing local files", () => {
  const g = gesture(false);
  g.mouse("mousemove", 2);
  g.mouse("mouseup", 2);
  expect(g.drop).toHaveBeenCalledExactlyOnceWith("/src/dest");
  expect(g.prepare).not.toHaveBeenCalled();
});

it("reuses a slow download only after an early release outside", async () => {
  const g = gesture(false);
  g.mouse("mousemove", 3);
  g.mouse("mouseup", 3);
  await g.finish();
  expect(g.prepare).toHaveBeenCalledOnce();
  expect(g.dragFiles).not.toHaveBeenCalled();
  expect(g.remember).toHaveBeenCalledExactlyOnceWith(staged);
  expect(discardStage).not.toHaveBeenCalled();
});

it.each(["keydown", "blur", "mouseup"])("discards a pending download on %s inside the panel", async (type) => {
  const g = gesture();
  g.mouse(type, 2);
  await g.finish();
  expect(g.dragFiles).not.toHaveBeenCalled();
  expect(g.remember).not.toHaveBeenCalled();
  expect(discardStage).toHaveBeenCalledExactlyOnceWith(staged.dir);
  expect(g.drop).toHaveBeenCalledTimes(type === "mouseup" ? 1 : 0);
});
