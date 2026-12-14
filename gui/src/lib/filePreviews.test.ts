import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Previews } from "./filePreviews";
import type { FileEntry } from "./files";

const { stream } = vi.hoisted(() => ({ stream: vi.fn() }));
vi.mock("../api/client", () => ({ bridge: () => ({ stream }) }));

const file = (name: string): FileEntry => ({ name, kind: "file", size: 1024, time: 1 });
const target = { fleet: "f", instance: "i", gen: 3 };
beforeEach(() => { vi.useFakeTimers(); stream.mockReset(); });
afterEach(() => { vi.useRealTimers(); });

it("skips previews for folders passed through quickly without delaying an opened file", async () => {
  stream.mockImplementation(() => ({ done: Promise.resolve() }));
  const queue = new Previews(target, "/");
  const receive = vi.fn();
  const leave = queue.load(file("old.txt"), false, receive);
  await vi.advanceTimersByTimeAsync(80);
  leave();
  await vi.runAllTimersAsync();
  expect(stream).not.toHaveBeenCalled();

  const next = new Previews(target, "/src");
  next.load(file("other.txt"), false, receive);
  next.load(file("main.go"), true, receive);
  await vi.advanceTimersByTimeAsync(0);
  expect(stream.mock.calls[0]![1].paths).toEqual(["/src/main.go"]);
});

it("batches visible text, skips cancelled work and reuses only small previews", async () => {
  stream.mockImplementation((_method, params, handlers) => {
    for (const path of params.paths) handlers.data(new TextEncoder().encode(path));
    return { done: Promise.resolve() };
  });
  const queue = new Previews(target, "/src");
  const visible = file("main.go");
  const got = vi.fn();
  queue.load(visible, false, got);
  queue.load(file("hidden.txt"), false, got)();
  queue.load(file("lib.go"), false, got);
  await vi.runAllTimersAsync();
  expect(stream).toHaveBeenCalledExactlyOnceWith("files.read", {
    ...target, paths: ["/src/main.go", "/src/lib.go"], limit: 4096, document: false, poster: false,
  }, expect.anything());
  expect(got.mock.calls).toEqual([[{ text: "/src/main.go" }], [{ text: "/src/lib.go" }]]);
  queue.load(visible, false, got);
  expect(got).toHaveBeenCalledTimes(3);
  queue.load(visible, true, got);
  await vi.runAllTimersAsync();
  expect(stream).toHaveBeenCalledTimes(2);
  expect(stream.mock.calls[1]![1].limit).toBe(262144);
});

it("limits simultaneous streams, cancels offscreen work and prioritizes an open file", async () => {
  const running: (() => void)[] = [];
  const cancel = vi.fn();
  stream.mockImplementation(() => ({ done: new Promise<void>((resolve) => running.push(resolve)), cancel }));
  const queue = new Previews(target, "/");
  const receive = vi.fn();
  const pending = Array.from({ length: 8 }, (_, i) => queue.load({ ...file(i + ".png"), size: 1024 * 1024 }, false, receive));
  await vi.runAllTimersAsync();
  expect(stream).toHaveBeenCalledTimes(3);
  pending[0]!();
  expect(cancel).toHaveBeenCalledOnce();
  queue.load(file("large.mp4"), true, receive);
  running[0]!();
  await vi.runAllTimersAsync();
  expect(receive).not.toHaveBeenCalled();
  expect(stream.mock.calls[3]![1].paths).toEqual(["/large.mp4"]);
});
