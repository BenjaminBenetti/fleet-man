import { bridge, type Stream } from "../api/client";
import { host, type Host } from "../api/host";
import type { FileTarget } from "../lib/files";
import { refKey } from "../lib/instance";
import { confirm } from "../ui/overlay";

export type Operation = "upload" | "download" | "copy";
export type Progress = (completed: number, stream: Stream) => void;

export async function transfer(target: FileTarget, op: Operation, dir: string, paths: string[], progress: Progress): Promise<string[]> {
  const results: string[] = [];
  const stream = bridge().stream<string>("files.copy", { ...target, op, dir, paths }, {
    event(path) {
      results.push(path);
      progress(results.length, stream);
    },
  });
  progress(0, stream);
  await stream.done;
  return results;
}

export interface Staged {
  target: FileTarget;
  paths: string[];
  dir: string;
  local: string[];
}

// Keep the original only while it matches a native clipboard or drop.
// Never interpret text from the clipboard as paths on this computer.
let copied: Staged | undefined;
let dragged: Staged | undefined;
let copying: Promise<boolean> | undefined;

export async function stage(target: FileTarget, paths: string[], progress: Progress, copy = false): Promise<Staged | undefined> {
  const dir = await host.fileStage(copy);
  const selection: Staged = { target, paths, dir, local: [] };
  if (copy) copied = selection;
  try {
    selection.local = await transfer(target, "download", dir, paths, progress);
    if (selection.local.length === paths.length) return selection;
  } finally {
    // Cancelling the stream resolves it with only the completed items.
    if (selection.local.length !== paths.length) await host.discardStage(dir);
  }
}

export function copyFiles(target: FileTarget, paths: string[], progress: Progress): Promise<boolean> {
  const operation: Promise<boolean> = stage(target, paths, progress, true).then(async (selection) => {
    if (!selection) return false;
    let published = false;
    try {
      let result = copying === operation && await host.copyFiles(selection.local);
      if (result === "focus" && await confirm({
        title: "Files ready to copy",
        body: "The download finished while Fleet was in the background. Choose Copy, then paste in your file manager.",
        confirm: "Copy",
      })) result = copying === operation && await host.copyFiles(selection.local);
      published = result === true;
      return published;
    } finally {
      if (!published) await host.discardStage(selection.dir);
    }
  }).finally(() => {
    if (copying === operation) copying = undefined;
  });
  return copying = operation;
}

export async function dragFiles(desktop: Host, selection: Staged): Promise<void> {
  dragged = selection;
  await desktop.dragFiles(selection.local);
}

function sameInstance(a: FileTarget, b: FileTarget): boolean {
  return a.gen === b.gen && a.containerId === b.containerId && refKey(a) === refKey(b);
}

type Source = { op: Operation; paths: string[]; temporary?: boolean };

export async function clipboardSource(target: FileTarget): Promise<Source> {
  let files = await host.clipboardFiles();
  if (files.pending && files.pending === copied?.dir) {
    if (sameInstance(copied.target, target)) return { op: "copy", paths: copied.paths };
    if (await copying) files = await host.clipboardFiles();
  }
  if (files.temporary) return { op: "upload", paths: files.paths, temporary: true };
  return sourceOf(target, files.paths);
}

/** Keep clipboard pixels on disk only while the upload is using them. */
export async function pasteFiles(target: FileTarget, send: (op: Operation, paths: string[]) => Promise<void>): Promise<boolean> {
  const src = await clipboardSource(target);
  if (!src.paths.length) return false;
  try {
    await send(src.op, src.paths);
    return true;
  } finally {
    if (src.temporary) await Promise.all(src.paths.map((path) => host.removeTemp(path)));
  }
}

/** A drop or paste back in the same instance can copy there directly. */
export function sourceOf(target: FileTarget, local: string[]): Source {
  for (const source of [copied, dragged]) {
    if (source && local.length && sameInstance(source.target, target) &&
        source.local.length === local.length && source.local.every((p, i) => p === local[i])) {
      return { op: "copy", paths: source.paths };
    }
  }
  return { op: "upload", paths: local };
}
