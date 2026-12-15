import type { DragEvent } from "react";
import { dragFiles, type Staged } from "../actions/files";
import { errorText } from "../api/client";
import { host } from "../api/host";
import { basename, type FileEntry } from "../lib/files";
import { notify } from "../store/ui";

// Give the desktop time to see the pointer enter its drop target. Keep large
// selections, folders and links local to the instance until they leave the
// panel. A link's reported size says nothing about the size of its target.
export function prepareOnDrag(files: FileEntry[]): boolean {
  return files.length <= 24 && files.every((f) => f.kind === "file" && !f.link) &&
    files.reduce((sum, f) => sum + f.size, 0) <= 16 * 1024 * 1024;
}

interface Drag {
  paths: string[];
  eager: boolean;
  over(dest: string): void;
  drop(dest: string): void;
  prepare(): Promise<Staged | undefined>;
  remember(files: Staged): void;
}

export function trackDrag(e: DragEvent, panel: HTMLElement, drag: Drag): () => void {
  e.preventDefault();
  e.stopPropagation();
  const { paths, over, drop, prepare, remember } = drag;
  const doc = panel.ownerDocument;
  const win = doc.defaultView!;
  const controller = new win.AbortController();
  const options = { capture: true, signal: controller.signal };
  const ghost = doc.createElement("div");
  ghost.className = "file-drag truncate";
  ghost.textContent = paths.length === 1 ? basename(paths[0]!) : paths.length + " items";
  doc.body.append(ghost);
  let preparing = false;
  let releasedOutside = false;

  function stop() {
    controller.abort();
    ghost.remove();
    over("");
  }

  async function native() {
    preparing = true;
    const selection = await prepare();
    if (!selection) return;
    if (controller.signal.aborted) {
      // The mouse was released before a slow copy finished. Never start
      // a drag after release. Reuse the prepared files on the next try.
      if (releasedOutside && panel.isConnected) {
        remember(selection);
        notify("info", "Files ready. Drag the selection again to drop it on your computer.");
      } else await host.discardStage(selection.dir);
      return;
    }
    stop();
    await dragFiles(win.fleetHost, selection);
    remember(selection);
  }

  function start() {
    if (!preparing) void native().catch((err) => { stop(); notify("error", errorText(err)); });
  }

  function position(event: { clientX: number; clientY: number }) {
    const { clientX: x, clientY: y } = event;
    ghost.style.transform = "translate(" + (x + 10) + "px," + (y + 12) + "px)";
    const el = doc.elementFromPoint(x, y);
    const outside = !panel.contains(el);
    const dest = outside || el?.closest(".file-item.is-selected") ? "" : el?.closest<HTMLElement>("[data-file-dir]")?.dataset.fileDir ?? "";
    over(dest);
    return { outside, dest };
  }

  position(e);
  win.addEventListener("mousemove", (event) => {
    if (!(event.buttons & 1)) return stop();
    if (position(event).outside) start();
  }, options);
  win.addEventListener("mouseup", (event) => {
    const { outside, dest } = position(event);
    releasedOutside = outside;
    if (outside) start();
    stop();
    if (dest && !paths.includes(dest)) drop(dest);
  }, options);
  win.addEventListener("keydown", (event) => {
    if (event.key === "Escape") { event.stopPropagation(); stop(); }
  }, options);
  win.addEventListener("blur", stop, { signal: controller.signal });
  if (drag.eager) start();
  return stop;
}
