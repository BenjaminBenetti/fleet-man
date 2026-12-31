// A synthetic daemon and desktop endpoint for the production renderer.
// There is no session creation or package installation on the test machine.
(() => {
  const fleet = "demo", instance = "workspace", key = fleet + "/" + instance;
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
  const fixture = window.fixture = { calls: [], attaches: [], problems: [], patches: [] };
  let active;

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
    constructor(url) {
      super();
      const p = Object.fromEntries(url.searchParams);
      this.index = runtime.desktops.findIndex(d => d.id === p.id);
      if (this.index < 0 || p.fleet !== fleet || p.instance !== instance || p.gen !== "1") throw Error("Unexpected desktop target");
      fixture.attaches.push(p.id);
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
      if (data[0] !== 3 || data[1] !== 0) return;
      const frame = new Uint8Array(16 + 640 * 360 * 4);
      frame.set([0,0,0,1, 0,0,0,0, 2,128,1,104, 0,0,0,0]);
      const color = this.index === 0 ? [29, 97, 112, 255] : [99, 61, 131, 255];
      for (let i = 16; i < frame.length; i += 4) frame.set(color, i);
      this.emit(frame);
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
  window.fleetHost = new Proxy({
    init: { platform: "linux", nativeFrame: true, home: "/demo", electron: "fixture", ws: "ws://fixture.invalid/ws" },
    onWindowState: () => () => {},
  }, { get: (obj, k) => k in obj ? obj[k] : async () => undefined });

  window.WebSocket = class {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSING = 2;
    static CLOSED = 3;
    constructor(address) {
      const url = new URL(address);
      if (url.pathname === "/desktop") return new Screen(url);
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
      if (m === "app.info") return reply({ r: { platform: "linux", hostname: "demo", tmux: true } });
      if (m === "prefs.get") return reply({ r: { expanded: { [key]: true }, welcomed: true } });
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
