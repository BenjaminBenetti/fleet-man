import type { DragEvent } from "react";
import { dragFiles, type Staged } from "../actions/files";
import { errorText } from "../api/client";
import { host } from "../api/host";
import { basename, type Directory, type FileEntry } from "../lib/files";
import { notify } from "../store/ui";

// Give the desktop time to see the pointer enter its drop target. Keep large
// selections, folders and links local to the instance until they leave the
// panel. A link's reported size says nothing about the size of its target.
export function prepareOnDrag(files: FileEntry[]): boolean {
  return files.length <= 24 && files.every((f) => f.kind === "file" && !f.link) &&
    files.reduce((sum, f) => sum + f.size, 0) <= 16 * 1024 * 1024;
}

interface Drag {
  folder: Directory;
  paths: string[];
  eager: boolean;
  pointerId?: number;
  over(dest: string): void;
  drop(dest: string): void;
  prepare(): Promise<Staged | undefined>;
}

export interface FileDrag {
  cancel(): void;
  download?: { folder: Directory; paths: string[]; files: Promise<Staged | undefined>; expires?: number };
}

export function trackDrag(e: DragEvent, panel: HTMLElement, drag: Drag, previous?: FileDrag): FileDrag {
  e.preventDefault();
  e.stopPropagation();
  previous?.cancel();
  const { folder, paths, pointerId, over, drop, prepare } = drag;
  let releasedOutside = false;
  const current: FileDrag = { cancel() { releasedOutside = false; stop(); } };
  // A second drag can start before the first download finishes. Transfer
  // ownership so only the latest gesture can use or discard the files.
  const last = previous?.download;
  if (previous && last && last.folder === folder && (!last.expires || Date.now() < last.expires) &&
      last.paths.length === paths.length && paths.every((p, i) => p === last.paths[i])) {
    current.download = last;
    previous.download = undefined;
  }
  const doc = panel.ownerDocument;
  const win = doc.defaultView!;
  const controller = new win.AbortController();
  const options = { capture: true, signal: controller.signal };
  const ghost = doc.createElement("div");
  ghost.className = "file-drag truncate";
  ghost.textContent = paths.length === 1 ? basename(paths[0]!) : paths.length + " items";
  doc.body.append(ghost);
  let preparing = false;
  let outsideWindow = false;

  // Alt+Tab changes focus even while the original window still has the
  // pointer. Keep tracking that press until release, cancellation or handoff.
  if (pointerId !== undefined) {
    try { panel.setPointerCapture(pointerId); } catch { /* the pointer is no longer active */ }
  }
  function stop() {
    if (controller.signal.aborted) return;
    controller.abort();
    if (pointerId !== undefined && panel.hasPointerCapture(pointerId)) panel.releasePointerCapture(pointerId);
    ghost.remove();
    over("");
  }

  async function native() {
    preparing = true;
    const download = current.download ??= { folder, paths, files: prepare() };
    const selection = await download.files;
    if (!current.download) return;
    if (!selection) {
      current.download = undefined;
      return;
    }
    if (controller.signal.aborted) {
      // The mouse was released before a slow copy finished. Never start
      // a drag after release. Reuse the prepared files on the next try.
      if (releasedOutside && panel.isConnected) {
        download.expires = Date.now() + 30000;
        notify("info", "Files ready. Drag the selection again to drop it on your computer.");
      } else if (!download.expires) {
        current.download = undefined;
        await host.discardStage(selection.dir);
      }
      return;
    }
    stop();
    // GNOME Files can decline a late drag until it sees pointer motion.
    if (outsideWindow || !doc.hasFocus()) notify("info", "Files ready. Move over the destination until you see the copy cursor.");
    download.expires = Date.now() + 30000;
    await dragFiles(win.fleetHost, selection);
  }

  function start() {
    if (!preparing) void native().catch((err) => {
      current.download = undefined;
      stop();
      notify("error", errorText(err));
    });
  }

  function position(event: { clientX: number; clientY: number }) {
    const { clientX: x, clientY: y } = event;
    ghost.style.transform = "translate(" + (x + 10) + "px," + (y + 12) + "px)";
    // Pointer capture can report coordinates over a folder behind another app.
    const el = doc.hasFocus() ? doc.elementFromPoint(x, y) : null;
    outsideWindow = !el;
    const outside = !panel.contains(el);
    const dest = outside || el?.closest(".file-item.is-selected") ? "" : el?.closest<HTMLElement>("[data-file-dir]")?.dataset.fileDir ?? "";
    over(dest);
    return { outside, dest };
  }

  position(e);
  win.addEventListener("pointermove", (event) => {
    if (pointerId !== undefined && event.pointerId !== pointerId) return;
    if (!(event.buttons & 1)) return stop();
    if (position(event).outside) start();
  }, options);
  win.addEventListener("pointerup", (event) => {
    if (pointerId !== undefined && event.pointerId !== pointerId) return;
    const { outside, dest } = position(event);
    releasedOutside = outside;
    if (outside) start();
    stop();
    if (dest && !paths.includes(dest)) drop(dest);
  }, options);
  function cancel(event: PointerEvent) {
    if (event.pointerId === pointerId) stop();
  }
  win.addEventListener("pointercancel", cancel, options);
  win.addEventListener("lostpointercapture", cancel, options);
  win.addEventListener("keydown", (event) => {
    if (event.key === "Escape") { event.stopPropagation(); stop(); }
  }, options);
  win.addEventListener("blur", () => {
    if (pointerId === undefined || !panel.hasPointerCapture(pointerId)) return stop();
    over("");
    start();
  }, { signal: controller.signal });
  if (current.download || drag.eager) start();
  return current;
}
