import type RFB from "@novnc/novnc";
import { BridgeError } from "../api/client";
import type { Host } from "../api/host";
import { clipboardProblem } from "./viewer";

type Direction = "get" | "set";
type Key = "c" | "x" | "v";
type Reply = { text?: string; rfb?: boolean; changed?: boolean };

interface ClipboardOptions {
  local: Pick<Host, "init" | "readClipboard" | "writeClipboard">;
  client: Pick<RFB, "focus" | "clipboardPasteFrom" | "sendKey">;
  selection: { current: { text: string } };
  request: (direction: Direction | "before-copy", text: string) => Promise<Reply>;
  active: () => boolean;
  busy: (direction?: Direction) => void;
  notify: (kind: "info" | "success" | "error", message: string) => void;
}

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));
const copyTimeout = 1200;
// A quick switch between split desktops can interrupt a pending copy. Keep
// only the time of interruption, never clipboard contents, across viewers.
const interrupted = new WeakMap<Document, number>();
type Copy = { cut: boolean; done?: Promise<"copied" | "unchanged" | void> };

function shortcut(e: KeyboardEvent, mac: boolean): Key | undefined {
  if (e.type !== "keydown" || e.altKey || e.isComposing || e.ctrlKey === e.metaKey || (e.metaKey && !mac)) return;
  const key = e.key.toLowerCase();
  if (key === "c" || key === "v" || (key === "x" && !e.shiftKey)) return key;
}

/** Clipboard access belongs to a single connected viewer. A clipboard update
 * from the instance alone must never read or write this computer's clipboard. */
export function desktopClipboard(screen: HTMLElement, options: ClipboardOptions) {
  const { local, client, selection, request, notify, busy } = options;
  const doc = screen.ownerDocument;
  const win = doc.defaultView!;
  const panel = screen.parentElement!;
  let disposed = false;
  let generation = 0;
  let queue: Promise<void> | undefined;
  let copying: Copy | undefined;
  let failedPaste = false;
  const held = new Set<string>();

  const connected = () => !disposed && screen.isConnected && screen.ownerDocument === doc && options.active();
  const focused = () => connected() && doc.hasFocus() && screen.contains(doc.activeElement);
  const cancel = () => {
    generation++;
    queue = undefined;
    if (copying && doc.hasFocus()) interrupted.set(doc, Date.now());
    copying = undefined;
    failedPaste = false;
    held.clear();
  };

  const read = async (direction: "get" | "before-copy" = "get") => {
    const reply = await request(direction, "");
    const text = reply.rfb ? selection.current.text : reply.text ?? "";
    return { text, changed: reply.changed };
  };
  const write = async (text: string, current: () => boolean) => {
    const start = performance.now();
    const reply = await request("set", text);
    if (current() && reply.rfb) {
      client.clipboardPasteFrom(text);
      selection.current = { text };
      // Extended RFB clipboard sends an offer. The server requests the
      // bytes only when the application pastes, adding a round trip.
      return Math.min(250, performance.now() - start);
    }
    return 0;
  };

  const report = (e: unknown) => notify("error", e instanceof BridgeError ? e.message : "Could not transfer clipboard text");

  // Ctrl+C can be an interrupt. Only export a fresh selection after the
  // application handles the key, never an unrelated, older guest clipboard.
  const receive = async (before: string | undefined, current: () => boolean): Promise<"copied" | "unchanged" | void> => {
    const seen = selection.current;
    for (const delay of [50, 125]) {
      await wait(delay);
      if (!current()) return;
      const { text, changed } = await read();
      if (!current()) return;
      const fresh = before !== undefined && (before !== text || changed);
      const announced = seen !== selection.current && selection.current.text === text;
      if (!text || (!fresh && !announced)) continue;
      const problem = clipboardProblem(text);
      if (problem) return notify("error", problem);
      await local.writeClipboard(text);
      return "copied";
    }
    return "unchanged";
  };

  const transfer = async (direction: Direction, send?: () => void, cut = false) => {
    const ticket = generation;
    const current = () => ticket === generation && (send ? focused() : connected());
    if (!current()) return;
    if (!send) busy(direction);
    try {
      if (direction === "get" && send) {
        // A second interrupt must not wait for a previous clipboard read.
        const copy: Copy = copying = { cut };
        interrupted.delete(doc);
        const valid = () => current() && copying === copy;
        // A slow or missing helper must not swallow an interrupt or cut.
        const before = await Promise.race([read("before-copy").catch(() => undefined), wait(copyTimeout)]);
        if (!valid()) return;
        // Do not hold Ctrl or delay ordinary typing while the application
        // copies. A subsequent paste does need to wait for this selection.
        copy.done = receive(before?.text, valid)
          .catch((e) => { if (valid()) report(e); })
          .finally(() => { if (copying === copy) copying = undefined; });
        send();
        return;
      }
      if (direction === "set" && send) {
        const stopped = interrupted.get(doc);
        interrupted.delete(doc);
        if (stopped !== undefined && Date.now() - stopped < copyTimeout) {
          return notify("info", "Copy was interrupted. Paste again to use this computer’s clipboard.");
        }
        const previous = copying;
        if (previous?.done) {
          const result = await Promise.race([previous.done, wait(copyTimeout)]);
          if (!current()) return;
          if (!result) {
            if (previous === copying) {
              copying = undefined;
              notify("error", "Copy timed out. Try copying again.");
            }
            return;
          }
          // Cutting the same text twice may produce no new announcement.
          // Paste the guest's own selection instead of overwriting it.
          if (previous.cut && result === "unchanged") {
            send();
            await wait(20);
            return;
          }
        }
      }
      const text = direction === "set" ? await local.readClipboard() : (await read()).text;
      if (!current()) return;
      if (!text) {
        // The guest may still have a local, non-text selection.
        if (send) return send();
        return notify("info", direction === "set" ? "Copy some text on this computer first" : "Copy some text inside the desktop first");
      }
      const problem = clipboardProblem(text);
      if (problem) return notify("error", problem);
      let roundTrip = 0;
      if (direction === "set") roundTrip = await write(text, current);
      else await local.writeClipboard(text);
      if (!current()) return;
      if (send) {
        send();
        // Let the guest read its selection before replaying buffered keys
        // such as Enter. GTK completes even a local paste asynchronously.
        await wait(20 + roundTrip);
        return;
      }
      notify("success", direction === "set" ? "Text sent. Paste it inside the desktop." : "Text copied to this computer");
      client.focus({ preventScroll: true });
    } catch (e) {
      if (current()) report(e);
    } finally {
      if (!send && !disposed) busy();
    }
  };

  // Keep subsequent keys (notably Ctrl-up and Enter) in order while a
  // clipboard request is in flight. Replay into noVNC in the panel's window.
  // Synthetic events cannot themselves start another clipboard operation.
  const track = (e: KeyboardEvent) => {
    if (e.type === "keyup") held.delete(e.code);
    else held.add(e.code);
  };
  const key = (e: KeyboardEvent) => {
    if (!e.isTrusted || e.defaultPrevented || !focused() || !screen.contains(e.target as Node)) return;
    // Leaving capture and requesting pointer lock need the original event,
    // even while another keystroke is waiting on the clipboard.
    if (e.key === "Escape" || (e.ctrlKey && e.altKey && (e.code === "KeyG" || e.code === "KeyM"))) return;
    const action = shortcut(e, local.init.platform === "darwin");
    if (!action && !queue) return track(e);
    e.preventDefault();
    e.stopPropagation();
    if (action && e.repeat) return;
    const target = e.target!;
    const ticket = generation;
    const dispatch = (type: string, init: KeyboardEventInit = e) => target.dispatchEvent(new win.KeyboardEvent(type, init));
    const run = () => {
      if (ticket !== generation || !focused()) return;
      if (!action) {
        // Never submit an older command after a failed paste. Still release
        // the physical modifiers that came up during the transfer.
        if (failedPaste && e.key === "Enter") return;
        track(e);
        dispatch(e.type);
        return;
      }
      if (action === "v") failedPaste = true;
      return transfer(action === "v" ? "set" : "get", () => {
        if (action === "v") failedPaste = false;
        if (e.metaKey) {
          // noVNC maps Command to Alt or Super. Release it before sending
          // the Linux equivalent of a macOS clipboard shortcut.
          for (const code of ["MetaLeft", "MetaRight"]) dispatch("keyup", { code, key: "Meta" });
        }
        // A modifier already held when the canvas gained focus has no
        // keydown in this viewer. macOS can release Shift under Command.
        const ctrl = !held.has("ControlLeft") && !held.has("ControlRight");
        const shift = e.shiftKey && (e.metaKey || (!held.has("ShiftLeft") && !held.has("ShiftRight")));
        if (ctrl) client.sendKey(0xffe3, "ControlLeft", true);
        if (shift) client.sendKey(0xffe1, "ShiftLeft", true);
        if (e.metaKey) client.sendKey(action.charCodeAt(0), e.code);
        else {
          dispatch("keydown");
          dispatch("keyup");
        }
        if (shift) client.sendKey(0xffe1, "ShiftLeft", false);
        if (ctrl) client.sendKey(0xffe3, "ControlLeft", false);
      }, action === "x");
    };
    const next = (queue ?? Promise.resolve()).then(run);
    queue = next;
    void next.finally(() => {
      if (queue === next) {
        queue = undefined;
        failedPaste = false;
      }
    });
  };

  panel.addEventListener("keydown", key, true);
  panel.addEventListener("keyup", key, true);
  screen.addEventListener("focusout", cancel);
  win.addEventListener("blur", cancel);
  return {
    transfer,
    dispose() {
      disposed = true;
      cancel();
      panel.removeEventListener("keydown", key, true);
      panel.removeEventListener("keyup", key, true);
      screen.removeEventListener("focusout", cancel);
      win.removeEventListener("blur", cancel);
    },
  };
}
