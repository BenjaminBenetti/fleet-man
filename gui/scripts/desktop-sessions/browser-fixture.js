// A synthetic daemon and desktop endpoint for the production renderer.
// There is no session creation or package installation on the test machine.
(() => {
  const fleet = "demo", instance = "workspace", key = fleet + "/" + instance;
  const platform = navigator.platform === "MacIntel" ? "darwin" : navigator.platform === "Win32" ? "win32" : "linux";
  const settings = {
    accelerator: "", layoutPresets: [{ name: "split", layout: "", paneCommands: ["", ""] }],
    agents: [], triggers: [], workflows: [], customMounts: [], customMountHostFolders: {}, coderParameters: [],
  };
  const item = { name: instance, status: "INSTANCE_STATUS_RUNNING", backend: "BACKEND_TYPE_DEVCONTAINER", containerId: "demo", warnings: [] };
  const state = { fleets: { [fleet]: { name: fleet, remote: "file:///demo", instances: [item], settings } }, groupLayouts: {} };
  const runtime = { fleet, instance, sessions: [], desktops: [] };
  const environments = [
    { id: "xfce", name: "Xfce", installed: false },
    { id: "kde", name: "KDE Plasma", installed: true },
    { id: "gnome", name: "GNOME", unavailableReason: "Unsupported compositor" },
    { id: "hyprland", name: "Hyprland", unavailableReason: "No GPU render device", canRequestAccelerator: true },
  ];
  const devices = [
    { id: "renderD128", name: "AMD Radeon RX 9070 XT · 16 GiB" },
    { id: "renderD129", name: "AMD Radeon 610M · 2 GiB" },
  ];
  const fixture = window.fixture = {
    platform, calls: [], attaches: [], problems: [], patches: [], sizes: [],
    local: "", reads: 0, writes: [], keys: [], superKeys: [], pastes: [], clipboard: [], relative: [], absolute: [],
  };
  fixture.diagnostics = () => Object.fromEntries(Object.entries(fixture).filter(([, v]) => typeof v !== "function"));
  const screens = new Map();
  let active;

  // RFB numbers are in network byte order. Each desktop has one monitor.
  const u16 = n => [(n >>> 8) & 255, n & 255];
  const u32 = n => [...u16(n >>> 16), ...u16(n)];
  const update = (x, y, width, height, encoding) =>
    [0, 0, 0, 1, ...u16(x), ...u16(y), ...u16(width), ...u16(height), ...u32(encoding)];

  class Pointer extends EventTarget {
    readyState = 1;
    constructor(url) {
      super();
      const p = Object.fromEntries(url.searchParams);
      this.n = Number(p.id);
      if (!screens.has(this.n) || p.fleet !== fleet || p.instance !== instance || p.gen !== "1") throw Error("Unexpected mouse target");
      queueMicrotask(() => this.dispatchEvent(new MessageEvent("message", { data: Uint8Array.of(1).buffer })));
    }
    send(data) {
      const frame = new DataView(data);
      const buttons = frame.getUint16(4);
      fixture.relative.push([this.n, frame.getInt16(0), frame.getInt16(2), buttons]);
      if (buttons === 0xffff) queueMicrotask(() => this.close());
    }
    close() {
      this.readyState = 3;
      this.dispatchEvent(new CloseEvent("close", { code: 1000 }));
    }
  }

  // The real noVNC client negotiates RFB 3.8 and requests a framebuffer.
  // A distinct color per session makes it possible to check the pixels
  // after a reconnect or tab switch, independent of titles and status text.
  class Screen extends EventTarget {
    binaryType = "arraybuffer";
    protocol = "";
    readyState = 0;
    onmessage = null;
    onopen = null;
    onerror = null;
    stage = 0;
    modifiers = new Set();
    text = "";
    constructor(url) {
      super();
      const p = Object.fromEntries(url.searchParams);
      this.index = runtime.desktops.findIndex(d => d.id === p.id);
      if (this.index < 0 || p.fleet !== fleet || p.instance !== instance || p.gen !== "1") throw Error("Unexpected desktop target");
      fixture.attaches.push(p.id);
      this.n = this.index + 1;
      screens.set(this.n, this);
      active = this;
      queueMicrotask(() => {
        if (this.readyState !== 0) return;
        this.readyState = 1;
        this.onopen();
        this.emit(new TextEncoder().encode("RFB 003.008\n"));
      });
    }
    emit(bytes) {
      queueMicrotask(() => this.readyState === 1 && this.onmessage({ data: Uint8Array.from(bytes).buffer }));
    }
    send(data) {
      switch (this.stage++) {
        case 0: return this.emit([1, 1]); // one security type, None
        case 1: return this.emit([0, 0, 0, 0]); // SecurityResult
        case 2: // ServerInit, 640 × 360, RGBX
          return this.emit([2,128,1,104, 32,24,0,1, 0,255,0,255,0,255, 0,8,16,0,0,0, 0,0,0,0]);
      }
      const msg = new DataView(data.buffer, data.byteOffset, data.byteLength);
      switch (data[0]) {
        case 3: // FramebufferUpdateRequest
          if (!data[1]) this.size(640, 360, 0);
          break;
        case 251: { // SetDesktopSize. noVNC won't send another until we acknowledge it.
          const width = msg.getUint16(2), height = msg.getUint16(4);
          fixture.sizes.push([this.n, width, height]);
          if (this.holdResize) this.ack = () => this.size(width, height, 1);
          else this.size(width, height, 1);
          break;
        }
        case 4: // KeyEvent
          this.key(msg.getUint32(4), data[1]);
          break;
        case 5: // PointerEvent
          fixture.absolute.push([this.n, data[1]]);
          break;
        case 6: // ClientCutText. The fixture uses the basic Latin-1 protocol.
          this.text = String.fromCharCode(...data.subarray(8));
          fixture.clipboard.push([this.n, this.text]);
          break;
      }
    }
    size(width, height, reason) {
      // ExtendedDesktopSize, both the initial capability and subsequent replies.
      this.emit([...update(reason, 0, width, height, -308), 1, 0, 0, 0,
        ...u32(this.n), 0, 0, 0, 0, ...u16(width), ...u16(height), ...u32(0)]);
      const frame = new Uint8Array(16 + width * height * 4);
      frame.set(update(0, 0, width, height, 0));
      const color = new Uint8Array(this.index === 0 ? [29, 97, 112, 255] : [99, 61, 131, 255]);
      new Uint32Array(frame.buffer, 16).fill(new Uint32Array(color.buffer)[0]);
      this.emit(frame);
    }
    cursor(visible) {
      // A one-pixel remote cursor or a zero-sized cursor when the desktop
      // draws its own pointer in the framebuffer.
      this.emit(visible ? [...update(0, 0, 1, 1, -239), 0, 0, 255, 0, 128] : update(0, 0, 0, 0, -239));
    }
    copy(text) {
      this.text = text;
      this.offered = true;
      if (!this.helper) this.emit([3, 0, 0, 0, ...u32(text.length), ...Array.from(text, c => c.charCodeAt(0))]);
    }
    key(code, down) {
      if (code === 0xffeb || code === 0xffec) {
        fixture.superKeys.push([this.n, code, down]);
        return;
      }
      const modifier = { 0xffe1: "Shift", 0xffe3: "Ctrl", 0xffe9: "Alt" }[code];
      if (modifier) {
        if (down) this.modifiers.add(modifier);
        else this.modifiers.delete(modifier);
        return;
      }
      if (!down) return;
      const key = code === 0xff0d ? "Enter" : String.fromCodePoint(code).toLowerCase();
      const chord = [...this.modifiers].sort().concat(key).join("+");
      fixture.keys.push([this.n, chord]);
      if (this.reading) fixture.problems.push("Typed " + chord + " before the guest received the paste");
      if (!this.modifiers.has("Ctrl")) return;
      if (key === "v") {
        // GTK reads the selection asynchronously after handling Ctrl+V.
        // Replaying Enter in the same turn puts it ahead of the paste.
        const text = this.text;
        this.reading = true;
        setTimeout(() => {
          fixture.pastes.push([this.n, text]);
          this.reading = false;
        }, 0);
      }
      if ((key === "c" || key === "x") && this.selection) this.copy(this.selection);
    }
    close(code = 1000) {
      if (this.readyState === 3) return;
      this.readyState = 3;
      const event = new CloseEvent("close", { code });
      this.dispatchEvent(event);
      this.onclose?.(event);
    }
  }
  fixture.drop = () => active.close(1011);
  fixture.screen = n => screens.get(n);
  window.fleetHost = new Proxy({
    init: { platform, nativeFrame: true, home: "/demo", electron: "fixture", ws: "ws://fixture.invalid/ws", desktopKeyboardLock: platform === "linux" },
    onWindowState: () => () => {},
    readClipboard: async () => { fixture.reads++; return fixture.local; },
    writeClipboard: async text => { fixture.writes.push(text); fixture.local = text; },
  }, { get: (obj, k) => k in obj ? obj[k] : async () => undefined });

  window.WebSocket = class {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSING = 2;
    static CLOSED = 3;
    constructor(address) {
      const url = new URL(address);
      if (url.pathname === "/desktop") return url.searchParams.get("channel") === "pointer" ? new Pointer(url) : new Screen(url);
      queueMicrotask(() => {
        this.onopen();
        this.push("ready", {});
        this.push("conn", { state: "connected", gen: 1, endpoint: { key: "local", kind: "local" } });
        this.push("stateChanged", { state });
        this.push("runtimeChanged", { runtime: [runtime] });
      });
    }
    push(push, d) { this.onmessage({ data: JSON.stringify({ push, d }) }); }
    send(raw) {
      const { id, m, p } = JSON.parse(raw);
      const reply = body => queueMicrotask(() => this.onmessage({ data: JSON.stringify({ id, ...body }) }));
      const method = p?.method ?? m;
      fixture.calls.push(method);
      if (m === "app.log") fixture.problems.push(p.message);
      if (m === "app.info") return reply({ r: { platform, hostname: "demo", tmux: true } });
      if (m === "prefs.get") return reply({ r: { expanded: { [key]: true }, welcomed: true } });
      if (m === "desktop.clipboard") {
        const screen = screens.get(Number(p.id));
        if (p.fleet !== fleet || p.instance !== instance || p.gen !== 1 || !screen) throw Error("Unexpected clipboard target");
        if (!screen.helper) return reply({ r: { rfb: true } });
        // A nested Wayland compositor has a separate clipboard, with no
        // RFB notification. Paste must wait for this channel to finish.
        if (p.direction === "before-copy" || p.direction === "get") {
          if (p.direction === "before-copy") screen.offered = false;
          const send = () => reply({ r: { text: screen.text, changed: screen.offered } });
          if (screen.holdCopy && screen.text === screen.selection) screen.finishCopy = send;
          else send();
          return;
        }
        return setTimeout(() => {
          screen.text = p.text;
          fixture.clipboard.push([screen.n, screen.text]);
          reply({ r: {} });
        }, 50);
      }
      if (method === "ListDesktopEnvironments") return reply({ r: { environments, distro: "Debian" } });
      if (method === "CreateDesktop") {
        const env = environments.find(e => e.id === p.request.environment);
        if (m !== "rpcStream" || env?.id !== "xfce" || p.request.name) throw Error("Expected an automatically named Xfce desktop");
        reply({ ev: { step: env.installed ? "Starting Xfce" : "Installing Xfce", launching: env.installed } });
        fixture.finish = () => {
          const n = runtime.desktops.length + 1;
          const ready = { id: String(n).padStart(32, "0"), name: "xfce-" + n, environment: env.id, environmentName: env.name };
          env.installed = true;
          runtime.desktops.push(ready);
          this.push("runtimeChanged", { runtime: [runtime] });
          reply({ ev: { ready } });
          reply({ end: true });
          delete fixture.finish;
        };
        return;
      }
      if (method === "GetCacheUsage") return reply({ r: { caches: [], unavailable: [] } });
      if (method === "ListAccelerators") {
        fixture.finishProbe = () => reply({ r: { devices } });
        return;
      }
      if (m === "settings.patch") {
        fixture.patches.push(p.patch);
        Object.assign(settings, p.patch);
        this.push("stateChanged", { state });
        return reply({ r: { warnings: [] } });
      }
      reply({ r: {} });
    }
  };
})();
