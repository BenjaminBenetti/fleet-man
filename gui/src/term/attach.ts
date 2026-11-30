// Puts files where a terminal's program can read them, and pastes their paths.
// Coding agents turn the pasted path of an image into an attachment, as they do
// when a file is dropped on a terminal of their own machine.
import { bridge, errorText } from "../api/client";
import { host, pathOf } from "../api/host";
import { keepsCtrlV, pastes, remotePath } from "../lib/attach";
import { notify } from "../store/ui";
import type { FleetTerminal } from "./terminal";

const PAUSE = 60;
const id = () => Math.random().toString(16).slice(2, 8).padEnd(6, "0");

/** Pastes files of this machine. What is typed meanwhile waits behind them. */
export async function attachFiles(t: FleetTerminal, files: string[] | Promise<string[]>): Promise<void> {
  const { fleet, instance } = t.source.params as { fleet?: string; instance?: string };
  const held = t.hold("Attaching…");
  const done: string[] = [];
  try {
    for (const path of await files) {
      if (held.cancelled) break;
      if (!instance) {
        done.push(path);
        continue;
      }
      const name = path.split(/[\\/]/).pop()!;
      held.say(`Attaching ${name}…`);
      try {
        done.push((await bridge().call<{ path: string }>("copy.run", { src: { path }, dst: { fleet, instance, path: remotePath(path, id()) } })).path);
      } catch (e) {
        notify("error", `Could not attach ${name}: ${errorText(e)}`);
      }
      void host.removeTemp(path);
    }
    for (const [i, text] of pastes(done).entries()) {
      if (i > 0) await new Promise((r) => setTimeout(r, PAUSE));
      if (held.cancelled) return;
      t.pasteIn(held, text);
    }
  } catch (e) {
    notify("error", `Could not attach: ${errorText(e)}`);
  } finally {
    held.release();
  }
}

/** Files that were dropped or pasted; a picture from a web page has no path. */
export async function pathsOf(files: File[], doc: Document): Promise<string[]> {
  const out: string[] = [];
  for (const f of files) {
    const path = pathOf(f, doc);
    if (path) out.push(path);
    else out.push(await host.saveTemp(f.name || `image.${f.type.split("/")[1] || "png"}`, new Uint8Array(await f.arrayBuffer())));
  }
  return out;
}

/** Ctrl+V: a copied image is attached, unless the program in front has a use of
 * its own for the key. */
export async function ctrlV(t: FleetTerminal): Promise<void> {
  const { fleet, instance, session } = t.source.params as Record<string, string | undefined>;
  const held = t.hold("");
  let images: string[] = [];
  try {
    if (instance && session) images = await host.clipboardImages();
    if (images.length) {
      const r = await bridge().call<{ commands: string[] }>("session.commands", { fleet, instance, session }).catch(() => ({ commands: ["?"] }));
      if (keepsCtrlV(r.commands)) {
        for (const p of images) void host.removeTemp(p);
        images = [];
      }
    }
    if (!images.length) held.send("\x16");
  } finally {
    if (images.length) void attachFiles(t, images);
    held.release();
  }
}
