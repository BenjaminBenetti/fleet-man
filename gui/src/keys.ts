// Keyboard shortcuts. They all use Ctrl+Shift (⌘ on a Mac), which no program in
// a terminal sees, but for a few the TUI took from terminals too.
import { mac } from "./api/host";
import { commands } from "./commands";
import { cycleGroups } from "./actions/sessions";
import { openPalette } from "./ui/Palette";
import { hasDialog, ui } from "./store/ui";
import { groupController } from "./term/group";
import { setTerminalKeys, type FleetTerminal } from "./term/terminal";
import { ctrlV } from "./term/attach";
import { openFind } from "./panels/group";
import { closeActivePanel, focusTree, stepTab } from "./dock/focus";

const run = (id: string): boolean => {
  const c = commands().find((x) => x.id === id);
  c?.run();
  return !!c;
};

/** Shortcuts of every window; true when one ran. */
function shortcut(e: KeyboardEvent, t?: FleetTerminal): boolean {
  const main = mac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
  const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;

  if (main && e.shiftKey && !e.altKey) {
    switch (key) {
      case "p": openPalette("commands"); return true;
      case "d": return run("pane.right");
      case "e": return run("pane.down");
      case "w": closeActivePanel(); return true;
      case "n": return run("instance.new");
      case "s": return run("session.new");
      case "o": return run("panel.popout");
      case "m": return run("panel.max");
      case "t": return run("theme");
      case "x": focusTree(); return true;
      case "enter":
      case "Enter": return run("pane.zoom");
      case "]":
      case "}": return run("pane.next");
      case "[":
      case "{": return run("pane.prev");
      case "+":
      case "=": return run("term.in");
      case "_":
      case "-": return run("term.out");
      case "f": if (t) openFind(t); return !!t;
      case "c": if (t) void t.copy(); return !!t;
      case "v": if (t) void t.pasteClipboard(); return !!t;
      case "arrowleft":
      case "ArrowLeft":
      case "ArrowUp": return run("pane.prev");
      case "ArrowRight":
      case "ArrowDown": return run("pane.next");
    }
  }
  if (main && !e.shiftKey && !e.altKey) {
    if (key === ",") return run("settings");
    if (key === "/") return run("keys");
    if (key === "=") return run("zoom.in");
    if (key === "-") return run("zoom.out");
    if (key === "0") return run("zoom.reset");
    if (mac && key === "k") return openPalette("go"), true;
    if (mac && t && key === "c") return t.term.hasSelection() ? (void t.copy(), true) : false;
    if (mac && t && key === "v") return void t.pasteClipboard(), true;
    if (mac && t && key === "f") return openFind(t), true;
    if (mac && key === "w") return closeActivePanel(), true;
  }
  if (e.ctrlKey && !e.altKey && !e.metaKey) {
    if (!e.shiftKey && (key === "PageDown" || key === "PageUp")) {
      const c = ui().activeGroup ? groupController(ui().activeGroup!) : undefined;
      if (!c) return false;
      cycleGroups(c.ref, c.group, key === "PageDown" ? 1 : -1);
      return true;
    }
    if (key === "Tab") return stepTab(e.shiftKey ? -1 : 1), true;
    if (!e.shiftKey && key === "v" && t?.source.method === "pty.attach" && t.source.params["session"]) return void ctrlV(t), true;
    // Outside of terminals, where it is readline's.
    if (!mac && !t && !e.shiftKey && key === "k") return openPalette("go"), true;
    // Detach, as in the TUI.
    if (t?.source.method === "pty.attach" && t.source.params["session"] && !e.shiftKey && (key === "q" || key === "o")) return closeActivePanel(), true;
  }
  if (mac ? e.metaKey && e.shiftKey && key === "k" : e.ctrlKey && e.shiftKey && key === "k") return openPalette("go"), true;
  if (key === "F5" && !t) return run("refresh");
  if (key === "F1") return run("keys");
  return false;
}

export function windowKey(e: KeyboardEvent): void {
  if (e.defaultPrevented) return;
  const target = e.target as HTMLElement | null;
  // Terminals ask first (below); dialogs keep their keys.
  if (target?.closest?.(".term")) return;
  if (hasDialog() || ui().palette) return;
  if (shortcut(e)) {
    e.preventDefault();
    e.stopPropagation();
  }
}

export function installKeys(): void {
  setTerminalKeys((e, t) => shortcut(e, t));
}
