import { beforeEach, expect, it, vi } from "vitest";
import { clipboardSource, copyFiles, pasteFiles, sourceOf, stage, transfer } from "./files";

const { stream, host, confirm } = vi.hoisted(() => ({
  stream: vi.fn(),
  confirm: vi.fn(),
  host: { fileStage: vi.fn(), copyFiles: vi.fn(), discardStage: vi.fn(), clipboardFiles: vi.fn(), removeTemp: vi.fn() },
}));
vi.mock("../api/client", () => ({ bridge: () => ({ stream }) }));
vi.mock("../api/host", () => ({ host }));
vi.mock("../ui/overlay", () => ({ confirm }));

const target = { fleet: "alpha", instance: "one", gen: 2, containerId: "c" };
const files = ["/workspace/report.txt", "/workspace/notes"];
const local = ["/private/report.txt", "/private/notes"];
beforeEach(() => {
  vi.resetAllMocks();
  host.fileStage.mockResolvedValue("/private");
  host.copyFiles.mockResolvedValue(true);
  stream.mockImplementation((_method, _params, { event }) => ({
    done: Promise.resolve().then(() => { local.forEach(event); }),
  }));
});

it("reports the actual destinations and progress of a multi-file transfer", async () => {
  const progress = vi.fn();
  expect(await transfer(target, "download", "/private", files, progress)).toEqual(local);
  expect(stream).toHaveBeenCalledExactlyOnceWith("files.copy", { ...target, dir: "/private", op: "download", paths: files }, expect.anything());
  expect(progress.mock.calls.map(([n]) => n)).toEqual([0, 1, 2]);
});

it("copies directly only when both the native list and the original instance still match", async () => {
  expect(await copyFiles(target, files, vi.fn())).toBe(true);
  expect(host.copyFiles).toHaveBeenCalledExactlyOnceWith(local);
  expect(sourceOf(target, local)).toEqual({ op: "copy", paths: files });
  for (const change of [{ gen: 3 }, { fleet: "other" }, { instance: "two" }, { containerId: "new" }]) {
    expect(sourceOf({ ...target, ...change }, local)).toEqual({ op: "upload", paths: local });
  }
  expect(sourceOf(target, [local[0]!])).toEqual({ op: "upload", paths: [local[0]] });
  expect(sourceOf(target, [])).toEqual({ op: "upload", paths: [] });
});

it("can already paste in the instance during staging and honors a later clipboard change", async () => {
  let finish!: () => void;
  const pending = new Promise<void>((resolve) => { finish = resolve; });
  stream.mockImplementationOnce((_method, _params, { event }) => ({ done: pending.then(() => local.forEach(event)) }));
  host.clipboardFiles.mockResolvedValueOnce({ paths: [], pending: "/private" });
  host.copyFiles.mockResolvedValueOnce(false);
  const copying = copyFiles(target, files, vi.fn());
  await Promise.resolve();
  expect(await clipboardSource(target)).toEqual({ op: "copy", paths: files });
  finish();
  expect(await copying).toBe(false);
  expect(host.discardStage).toHaveBeenCalledExactlyOnceWith("/private");
  host.clipboardFiles.mockResolvedValueOnce({ paths: ["/home/me/new"] });
  expect(await clipboardSource(target)).toEqual({ op: "upload", paths: ["/home/me/new"] });
});

it("cleans up partial and failed transfers without publishing a partial clipboard", async () => {
  stream.mockImplementationOnce((_method, _params, { event }) => ({ done: Promise.resolve().then(() => event(local[0])) }));
  expect(await copyFiles(target, files, vi.fn())).toBe(false);
  expect(host.copyFiles).not.toHaveBeenCalled();
  stream.mockImplementationOnce(() => ({ done: Promise.reject(new Error("failed")) }));
  await expect(stage(target, files, vi.fn())).rejects.toThrow("failed");
  expect(host.discardStage).toHaveBeenCalledTimes(2);
});

it("discards the download when the desktop refuses the clipboard write", async () => {
  host.copyFiles.mockRejectedValueOnce(new Error("clipboard busy"));
  await expect(copyFiles(target, files, vi.fn())).rejects.toThrow("clipboard busy");
  expect(host.discardStage).toHaveBeenCalledExactlyOnceWith("/private");
});

it.each([true, false])("can finish a background copy in Fleet without downloading again (copy = %s)", async (copy) => {
  host.copyFiles.mockResolvedValueOnce("focus");
  confirm.mockResolvedValue(copy);
  expect(await copyFiles(target, files, vi.fn())).toBe(copy);
  expect(stream).toHaveBeenCalledOnce();
  expect(host.copyFiles).toHaveBeenCalledTimes(copy ? 2 : 1);
  expect(host.discardStage).toHaveBeenCalledTimes(copy ? 0 : 1);
});

it("keeps a pasted image until its upload finishes and removes it even on failure", async () => {
  const image = "/private/t-1/image.png";
  host.clipboardFiles.mockResolvedValue({ paths: [image], temporary: true });
  const send = vi.fn(async () => { expect(host.removeTemp).not.toHaveBeenCalled(); });
  expect(await pasteFiles(target, send)).toBe(true);
  expect(send).toHaveBeenCalledExactlyOnceWith("upload", [image]);
  expect(host.removeTemp).toHaveBeenCalledExactlyOnceWith(image);
  host.removeTemp.mockClear();
  send.mockRejectedValueOnce(new Error("interrupted"));
  await expect(pasteFiles(target, send)).rejects.toThrow("interrupted");
  expect(host.removeTemp).toHaveBeenCalledExactlyOnceWith(image);
});

it("never removes an original file or starts an empty paste", async () => {
  host.clipboardFiles.mockResolvedValueOnce({ paths: ["/home/me/image.png"] }).mockResolvedValueOnce({ paths: [] });
  const send = vi.fn();
  expect(await pasteFiles(target, send)).toBe(true);
  expect(await pasteFiles(target, send)).toBe(false);
  expect(send).toHaveBeenCalledExactlyOnceWith("upload", ["/home/me/image.png"]);
  expect(host.removeTemp).not.toHaveBeenCalled();
});
