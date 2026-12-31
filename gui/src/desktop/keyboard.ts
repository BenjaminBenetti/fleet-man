interface KeyboardOptions {
  focus: () => void;
  active: () => boolean;
  changed: (locked: boolean) => void;
  denied: () => void;
}

interface KeyboardLock {
  lock(): Promise<void>;
  unlock(): void;
}

type Request = { state: "entering" | "locking" | "locked" };

// Keyboard Lock belongs to a document. Two split viewers can trade focus
// while a fullscreen or lock request from the previous viewer is in flight.
const owners = new WeakMap<Document, Request>();
const exits = new WeakMap<Document, Promise<void>>();

/** Reserve host shortcuts on an explicit desktop click. Ordinary noVNC focus
 * (e.g. opening a tab or reconnecting) must never seize the host keyboard. */
export function bindKeyboard(screen: HTMLElement, options: KeyboardOptions) {
  const doc = screen.ownerDocument;
  const win = doc.defaultView!;
  const panel = screen.parentElement;
  const keyboard = (win.navigator as Navigator & { keyboard?: KeyboardLock }).keyboard;
  let request: Request | undefined;
  let disposed = false;
  let reported = false;

  const exitPanelLock = () => {
    // Ctrl+Alt+G leaves a genuinely fullscreen desktop on screen.
    if (doc.fullscreenElement !== doc.documentElement || exits.has(doc)) return;
    const exit = doc.exitFullscreen().catch(() => undefined);
    exits.set(doc, exit);
    void exit.then(() => exits.delete(doc));
  };
  const release = () => {
    if (!request) return;
    if (owners.get(doc) === request) {
      owners.delete(doc);
      keyboard?.unlock();
      exitPanelLock();
    }
    request = undefined;
    options.changed(false);
  };
  const capture = async () => {
    if (disposed || doc.hidden || !doc.hasFocus()) return;
    options.focus();
    if (request || !screen.contains(doc.activeElement)) return;
    const ticket: Request = { state: "entering" };
    request = ticket;
    owners.set(doc, ticket);
    const current = () => owners.get(doc) === ticket;
    try {
      if (!keyboard?.lock) throw new Error("Keyboard Lock unavailable");
      // Changing active panes can start the previous viewer's exit just
      // before this click. It would otherwise tear down the new lock.
      const exit = exits.get(doc);
      if (exit) await exit;
      if (!current()) return;
      // Chromium will resolve lock() in a normal window but only inhibit
      // compositor shortcuts in HTML fullscreen. Fleet's Linux preload
      // keeps a fullscreen document at the window's existing dimensions.
      if (!doc.fullscreenElement) await doc.documentElement.requestFullscreen();
      if (!current()) {
        if (!owners.has(doc)) exitPanelLock();
        return;
      }
      if (!options.active() || !screen.contains(doc.activeElement) ||
          (doc.fullscreenElement !== doc.documentElement && doc.fullscreenElement !== panel)) return release();
      ticket.state = "locking";
      await keyboard.lock();
      if (!current()) {
        if (!owners.has(doc)) keyboard.unlock();
        return;
      }
      ticket.state = "locked";
      reported = false;
      options.changed(true);
    } catch {
      if (!current()) return;
      release();
      if (!reported) options.denied();
      reported = true;
    }
  };

  const click = (e: MouseEvent) => { if (e.isTrusted && e.button === 0) void capture(); };
  const systemKey = (e: KeyboardEvent) => {
    // The canvas can already have typing focus when a session opens.
    // Keep Super and its chords entirely local until the user captures it.
    if (request?.state !== "locked" && (e.metaKey || e.code === "MetaLeft" || e.code === "MetaRight")) {
      e.preventDefault();
      e.stopPropagation();
    }
  };
  const visibility = () => { if (doc.hidden) release(); };
  const fullscreen = () => { if (request?.state !== "entering" && !doc.fullscreenElement) release(); };
  const focusOut = () => {
    // GNOME's "Allow inhibiting shortcuts" prompt temporarily takes window
    // focus without moving DOM focus. Chromium suspends the native grab for
    // that interval. Cancelling here would throw away the user's approval.
    if (doc.hasFocus() || !screen.contains(doc.activeElement)) release();
  };
  const focusIn = () => {
    if (!options.active() || !screen.contains(doc.activeElement)) release();
  };
  screen.addEventListener("mousedown", click, true);
  screen.addEventListener("keydown", systemKey, true);
  screen.addEventListener("focusout", focusOut);
  doc.addEventListener("visibilitychange", visibility);
  doc.addEventListener("fullscreenchange", fullscreen);
  win.addEventListener("focus", focusIn);
  win.addEventListener("pagehide", release);
  return {
    capture, release,
    async enterFullscreen() {
      // A toolbar click can race the document's exit triggered by focusout.
      // Never stack the panel on top of the windowed keyboard lock.
      release();
      await exits.get(doc);
      if (disposed || !panel?.isConnected) return;
      await panel.requestFullscreen();
      await capture();
    },
    dispose() {
      disposed = true;
      release();
      screen.removeEventListener("mousedown", click, true);
      screen.removeEventListener("keydown", systemKey, true);
      screen.removeEventListener("focusout", focusOut);
      doc.removeEventListener("visibilitychange", visibility);
      doc.removeEventListener("fullscreenchange", fullscreen);
      win.removeEventListener("focus", focusIn);
      win.removeEventListener("pagehide", release);
    },
  };
}
