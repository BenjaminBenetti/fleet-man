interface PointerOptions {
  nativeScroll?: boolean;
  active: () => boolean;
  changed: (locked: boolean) => void;
  error: (message: string) => void;
}

interface Frame { dx: number; dy: number; buttons: number }

interface Channel {
  socket: WebSocket;
  timer?: ReturnType<typeof setTimeout>;
  heartbeat?: ReturnType<typeof setInterval>;
  pending?: Frame[];
}

// Button bits follow X11 buttons 1–9. DOM swaps middle and right, and
// leaves no space for the four scroll buttons between right and back.
function buttonMask(buttons: number) {
  return (buttons & 1) | ((buttons & 2) << 1) | ((buttons & 4) >> 1) | ((buttons & 24) << 4);
}

function encode({ dx, dy, buttons }: Frame) {
  const data = new DataView(new ArrayBuffer(6));
  const bound = (n: number) => Math.max(-32768, Math.min(32767, n));
  data.setInt16(0, bound(dx));
  data.setInt16(2, bound(dy));
  data.setUint16(4, buttons);
  return data.buffer;
}

// Let the helper finish processing the button releases before closing the
// transport. The browser must still take the pointer back immediately.
function stop(socket: WebSocket) {
  try {
    socket.send(encode({ dx: 0, dy: 0, buttons: 0 }));
    socket.send(encode({ dx: 0, dy: 0, buttons: 0xffff }));
    const timer = setTimeout(() => socket.close(), 1000);
    socket.addEventListener("close", () => clearTimeout(timer), { once: true });
  } catch { socket.close(); }
}

/** RFB pointer events always carry absolute coordinates, even for buttons.
 * Lock the canvas's parent so noVNC gets no mouse events while the guest
 * receives relative motion and buttons together on the pointer channel. */
export function bindPointer(screen: HTMLElement, url: string, options: PointerOptions) {
  const doc = screen.ownerDocument;
  const win = doc.defaultView!;
  let disposed = false;
  const resume = () => screen.removeAttribute("data-pointer-paused");
  let channel: Channel | undefined;
  let request: object | undefined;
  let locked = false;
  let buttons = 0, wheelX = 0, wheelY = 0;
  let nativeScroll = options.nativeScroll;
  let scrollTimer: ReturnType<typeof setTimeout> | undefined;
  let idle: ReturnType<typeof setTimeout> | undefined;
  const wheels: WheelEvent[] = [];
  const active = () => !disposed && screen.isConnected && screen.ownerDocument === doc && options.active();
  const focused = () => active() && doc.hasFocus() && screen.contains(doc.activeElement);

  const release = () => stopCapture(true);
  const stopCapture = (blur: boolean) => {
    clearTimeout(idle);
    clearTimeout(scrollTimer);
    scrollTimer = undefined;
    wheels.length = 0;
    buttons = wheelX = wheelY = 0;
    if (channel) {
      const { socket, pending, timer, heartbeat } = channel;
      channel = undefined;
      clearTimeout(timer);
      clearInterval(heartbeat);
      if (!pending && socket.readyState === win.WebSocket.OPEN) stop(socket);
      else socket.close();
    }
    if (!request) return;
    request = undefined;
    if (locked) {
      locked = false;
      screen.setAttribute("data-pointer-paused", "");
      options.changed(false);
    }
    if (doc.pointerLockElement === screen) doc.exitPointerLock();
    // The viewer clears held keys on focusout and directly on Esc. Dropping
    // keyboard lock during Esc would also exit HTML fullscreen in Electron.
    if (blur && screen.contains(doc.activeElement)) screen.querySelector("canvas")?.blur();
  };
  const fail = (message = "Lost the connection for relative mouse input") => {
    if (!request) {
      // Older helpers have no pointer channel. Return these scrolls and
      // subsequent ones to noVNC without stealing focus or locking input.
      nativeScroll = false;
      const pending = wheels.splice(0);
      release();
      if (focused()) {
        const canvas = screen.querySelector("canvas");
        for (const e of pending) canvas?.dispatchEvent(new win.WheelEvent("wheel", e));
      }
      return;
    }
    release();
    options.error(message);
  };
  const send = (frame: Frame) => {
    if (!channel) return;
    if (!active()) return release();
    const { socket, pending } = channel;
    if (pending) {
      // Coalesce motion while the instance starts its input helper. Keep
      // button transitions in order and never replay an unbounded backlog.
      const last = pending.at(-1);
      // The helper moves first, then applies buttons. Never merge a move
      // into the button press that starts a drag.
      if (last?.buttons === frame.buttons && (last.dx || last.dy)) {
        last.dx += frame.dx;
        last.dy += frame.dy;
      } else if (pending.length < 64) pending.push(frame);
      else fail("The desktop is taking too long to accept mouse input");
      return;
    }
    try { socket.send(encode(frame)); } catch { fail(); }
  };
  const wheel = (e: WheelEvent) => {
    // Match noVNC's 50px wheel steps and 19px line conversion.
    const unit = e.deltaMode === 0 ? 1 : 19;
    wheelX += e.deltaX * unit;
    wheelY += e.deltaY * unit;
    const step = (button: number) => {
      send({ dx: 0, dy: 0, buttons: buttons | button });
      send({ dx: 0, dy: 0, buttons });
    };
    if (Math.abs(wheelX) >= 50) {
      step(wheelX < 0 ? 32 : 64);
      wheelX = 0;
    }
    if (Math.abs(wheelY) >= 50) {
      step(wheelY < 0 ? 8 : 16);
      wheelY = 0;
    }
  };
  const flushWheels = () => {
    if (!wheels.length || scrollTimer !== undefined || channel?.pending) return;
    if (!focused()) return release();
    wheels.splice(0).forEach(wheel);
  };
  const connect = () => {
    if (channel) return;
    try {
      const endpoint = new URL(url);
      endpoint.searchParams.set("channel", "pointer");
      const socket = new win.WebSocket(endpoint.href);
      const stream: Channel = { socket, pending: [] };
      channel = stream;
      socket.binaryType = "arraybuffer";
      const failed = () => {
        if (channel === stream) fail(stream.pending ? "Could not capture the mouse. Try a new desktop session." : undefined);
      };
      socket.addEventListener("close", ({ reason }) => {
        if (channel !== stream) return;
        // Show only the known actionable helper message, never raw stderr.
        if (reason === "GNOME mouse capture requires a new desktop session") fail(reason);
        else failed();
      });
      socket.addEventListener("error", failed);
      socket.addEventListener("message", ({ data }) => {
        if (channel !== stream) return;
        if (!active()) return release();
        if (!stream.pending || data?.byteLength !== 1 || new Uint8Array(data)[0] !== 1) return fail();
        clearTimeout(stream.timer);
        const pending = stream.pending;
        stream.pending = undefined;
        stream.heartbeat = setInterval(() => send({ dx: 0, dy: 0, buttons }), 10000);
        pending.forEach(send);
        flushWheels();
      });
      stream.timer = setTimeout(() => fail("Timed out connecting to the desktop pointer"), 10000);
    } catch {
      fail("Could not connect to the desktop pointer");
    }
  };
  const changed = () => {
    if (doc.pointerLockElement !== screen) {
      if (locked) release();
      return;
    }
    if (!request) return doc.exitPointerLock();
    if (!active()) return release();
    if (locked) return;
    locked = true;
    options.changed(true);
    connect();
    // Put any ordinary scrolls ahead of the first captured button event.
    wheels.splice(0).forEach(wheel);
  };
  const toggle = () => {
    if (request) return release();
    if (!active()) return;
    clearTimeout(idle);
    const canvas = screen.querySelector("canvas");
    // Finish a normal noVNC drag before switching input channels.
    if ((doc as Document & { captureElement?: Element }).captureElement === canvas) canvas?.blur();
    canvas?.focus({ preventScroll: true });
    const ticket = request = {};
    const denied = () => { if (request === ticket) fail("Could not lock the pointer. Click the desktop and try again."); };
    try {
      screen.requestPointerLock().then(() => {
        if (!request && doc.pointerLockElement === screen) doc.exitPointerLock();
      }, denied);
    } catch { denied(); }
  };

  // KWin's nested Hyprland backend can lose or multiply wheel ticks from
  // Xvnc. Give noVNC time to position the pointer (it batches moves for
  // 17ms), then inject only the wheel on the compositor's own seat.
  const scroll = (e: WheelEvent) => {
    const canvas = screen.querySelector("canvas");
    if (!canvas || e.target !== canvas) return;
    e.preventDefault();
    e.stopPropagation();
    if (!focused()) return;
    if (wheels.length < 64) wheels.push(e);
    canvas.dispatchEvent(new win.MouseEvent("mousemove", e));
    // Reuse one helper during a scroll gesture, then let it exit.
    clearTimeout(idle);
    if (!request) idle = setTimeout(release, 15000);
    if (scrollTimer === undefined) {
      scrollTimer = setTimeout(() => {
        scrollTimer = undefined;
        flushWheels();
      }, 18);
    }
    connect();
  };
  const mouse = (e: MouseEvent) => {
    if (!locked || doc.pointerLockElement !== screen) {
      if (locked) release();
      // Chromium restores the old cursor position on unlock. Passing that
      // absolute jump to a game can spin its camera. Wait for a new click.
      if (!screen.hasAttribute("data-pointer-paused")) {
        if (nativeScroll && e.type === "wheel") scroll(e as WheelEvent);
        return;
      }
      if (e.type === "mousedown") return resume();
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    if (e.type === "mousemove") {
      if (e.movementX || e.movementY) send({ dx: e.movementX, dy: e.movementY, buttons });
    } else if (e.type === "mousedown" || e.type === "mouseup") {
      buttons = buttonMask(e.buttons);
      send({ dx: 0, dy: 0, buttons });
    } else if (e.type === "wheel") {
      wheel(e as WheelEvent);
    }
  };
  const escape = (e: KeyboardEvent) => {
    if (!request || e.key !== "Escape") return;
    e.preventDefault();
    e.stopPropagation();
    stopCapture(doc.pointerLockElement !== screen);
  };
  const visibility = () => { if (doc.hidden) release(); };
  const mouseEvents = ["mousedown", "mousemove", "mouseup", "click", "auxclick", "contextmenu", "wheel"] as const;
  for (const type of mouseEvents) screen.addEventListener(type, mouse, { capture: true, passive: false });
  screen.addEventListener("keydown", escape, true);
  screen.addEventListener("focusin", resume);
  screen.addEventListener("focusout", release);
  doc.addEventListener("pointerlockchange", changed);
  doc.addEventListener("visibilitychange", visibility);
  win.addEventListener("blur", release);
  return {
    toggle, release,
    dispose() {
      disposed = true;
      release();
      resume();
      for (const type of mouseEvents) screen.removeEventListener(type, mouse, true);
      screen.removeEventListener("keydown", escape, true);
      screen.removeEventListener("focusin", resume);
      screen.removeEventListener("focusout", release);
      doc.removeEventListener("pointerlockchange", changed);
      doc.removeEventListener("visibilitychange", visibility);
      win.removeEventListener("blur", release);
    },
  };
}
