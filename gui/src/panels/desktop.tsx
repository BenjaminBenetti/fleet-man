import type { IDockviewPanelProps } from "dockview-react";
import { ClipboardCopy, ClipboardPaste, Fullscreen, Keyboard, Minimize, Monitor, RotateCw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { newSession } from "../actions/instances";
import { bridge, BridgeError } from "../api/client";
import { host } from "../api/host";
import { attachDesktop, desktopURL, clipboardProblem, type Display } from "../desktop/viewer";
import "../desktop/window";
import "../desktop/desktop.css";
import type { PanelParams } from "../dock/dock";
import { desktopLabel } from "../lib/desktops";
import { displayName, isRunning, refKey } from "../lib/instance";
import { useData, useInstance } from "../store/data";
import { hasDialog, notify, ui } from "../store/ui";
import { Button, Empty, IconButton, Kbd, Spinner } from "../ui/basic";

export function DesktopPanel({ api, params }: IDockviewPanelProps<PanelParams["desktop"]>) {
  const { fleet, instance, desktop } = params;
  const inst = useInstance(params);
  const running = isRunning(inst);
  const gen = useData((s) => s.bridgeUp && s.conn?.state === "connected" ? s.conn.gen : undefined);
  const session = useData((s) => s.runtime[refKey(params)]?.desktops?.find((d) => d.id === desktop));
  const root = useRef<HTMLDivElement>(null);
  const screen = useRef<HTMLDivElement>(null);
  const keyboard = useRef<HTMLButtonElement>(null);
  const [doc, setDoc] = useState<Document>();
  const [display, setDisplay] = useState<Display>({ state: "opening" });
  const [retry, setRetry] = useState(0);
  const [captured, setCaptured] = useState(false);
  const [fullscreen, setFullscreen] = useState(false);
  const clipboard = useRef("");
  const [transferring, setTransferring] = useState<"get" | "set">();
  const client = display.state === "ready" ? display.client : undefined;
  const active = useRef(client);

  // Dockview can move the same element into a different window or keep it
  // mounted behind another tab. Only stream while the screen is visible.
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    const moved = () => {
      clearTimeout(timer);
      timer = setTimeout(() => setDoc(api.isVisible ? screen.current?.ownerDocument : undefined), 0);
    };
    const subs = [api.onDidLocationChange(moved), api.onDidGroupChange(moved), api.onDidVisibilityChange(moved)];
    moved();
    return () => {
      clearTimeout(timer);
      subs.forEach((s) => s.dispose());
    };
  }, [api]);

  useEffect(() => {
    clipboard.current = "";
    setCaptured(false);
    const el = screen.current;
    if (!running || gen === undefined || !doc || el?.ownerDocument !== doc) {
      setDisplay({ state: "opening" });
      return;
    }
    const url = desktopURL(host.init.ws, { fleet, instance }, desktop, gen);
    return attachDesktop(el, url, {
      display: setDisplay,
      clipboard: (text) => { clipboard.current = text; },
      release: () => keyboard.current?.focus(),
    });
  }, [doc, running, fleet, instance, desktop, gen, retry]);

  useEffect(() => {
    setTransferring(undefined);
    if (!client) return;
    active.current = client;
    let timer: ReturnType<typeof setTimeout>;
    const focus = () => {
      clearTimeout(timer);
      timer = setTimeout(() => {
        if (api.isActive && !hasDialog() && !ui().palette) client.focus({ preventScroll: true });
      }, 0);
    };
    const sub = api.onDidActiveChange((e) => e.isActive && focus());
    focus();
    return () => {
      active.current = undefined;
      sub.dispose();
      clearTimeout(timer);
    };
  }, [api, client]);

  useEffect(() => {
    if (!doc) return;
    const changed = () => setFullscreen(doc.fullscreenElement === root.current);
    changed();
    doc.addEventListener("fullscreenchange", changed);
    return () => doc.removeEventListener("fullscreenchange", changed);
  }, [doc]);

  // noVNC captures a drag with an overlay added to the document body on
  // first use. In full screen the browser only sends mouse events inside
  // the fullscreen element. Keep the overlay there so it gets mouseup too.
  useEffect(() => {
    const panel = root.current;
    if (!doc || !panel || !fullscreen) return;
    let overlay: HTMLElement | null;
    const move = () => {
      overlay = doc.getElementById("noVNC_mouse_capture_elem");
      if (!overlay) return;
      observer.disconnect();
      panel.appendChild(overlay);
    };
    const observer = new MutationObserver(move);
    observer.observe(doc.body, { childList: true });
    move();
    return () => {
      observer.disconnect();
      if (overlay) doc.body.appendChild(overlay);
    };
  }, [doc, fullscreen]);

  useEffect(() => {
    if (doc && !client && doc.fullscreenElement === root.current) void doc.exitFullscreen().catch(() => undefined);
  }, [client, doc]);

  // Copy only on explicit action, so a remote application can neither read
  // nor replace this computer's clipboard in the background.
  const transfer = async (direction: "set" | "get") => {
    if (!client || gen === undefined || transferring) return;
    const current = () => active.current === client && screen.current?.isConnected && screen.current.ownerDocument === doc;
    const local = doc?.defaultView?.fleetHost ?? host;
    setTransferring(direction);
    try {
      const text = direction === "set" ? await local.readClipboard() : "";
      if (!current()) return;
      if (direction === "set") {
        if (!text) return notify("info", "Copy some text on this computer first");
        const problem = clipboardProblem(text);
        if (problem) return notify("error", problem);
      }
      // A Wayland desktop may have a separate clipboard inside the nested
      // compositor. Use the viewer only when the session explicitly asks.
      const result = await bridge().call<{ text?: string; rfb?: boolean }>("desktop.clipboard", {
        fleet, instance, id: desktop, gen, direction, text,
      });
      if (!current()) return;
      if (direction === "set") {
        if (result.rfb) {
          client.clipboardPasteFrom(text);
          clipboard.current = text;
        }
        notify("success", "Text sent. Paste it inside the desktop.");
      } else {
        const remote = result.rfb ? clipboard.current : result.text;
        if (!remote) return notify("info", "Copy some text inside the desktop first");
        const problem = clipboardProblem(remote);
        if (problem) return notify("error", problem);
        await local.writeClipboard(remote);
        if (!current()) return;
        notify("success", "Text copied to this computer");
      }
      client.focus({ preventScroll: true });
    } catch (e) {
      if (current()) notify("error", e instanceof BridgeError ? e.message : "Could not transfer clipboard text");
    } finally {
      if (current()) setTransferring(undefined);
    }
  };
  const toggleFullscreen = async () => {
    try {
      if (fullscreen) await doc?.exitFullscreen();
      else await root.current?.requestFullscreen();
      client?.focus({ preventScroll: true });
    } catch {
      notify("error", "Could not switch full screen mode");
    }
  };

  const close = <Button onClick={() => api.close()}>Close</Button>;
  const icon = <Monitor size={20} />;
  const name = inst ? displayName(inst) : instance;
  const shown = () => {
    if (gen === undefined) return <Empty icon={<Spinner size={20} />} title="Waiting for Fleet to reconnect…" actions={close} />;
    if (!running) return <Empty icon={icon} title={inst ? `${name} is not running` : `${name} is gone`} actions={close}>Stopping the instance ends its desktop sessions.</Empty>;
    switch (display.state) {
      case "ready": return null;
      case "ended":
        return <Empty icon={icon} title="Desktop session ended" actions={<>{close}<Button variant="primary" onClick={() => newSession({ fleet, instance })}>New session…</Button></>} />;
      case "failed":
        return (
          <Empty icon={icon} title="Could not connect to the desktop" actions={
            <>{close}<Button variant="primary" icon={<RotateCw size={14} />} onClick={() => setRetry((n) => n + 1)}>Try again</Button></>
          }>
            <span className="selectable">{display.message}</span>
          </Empty>
        );
      default:
        return <Empty icon={<Spinner size={20} />} title={display.state === "reconnecting" ? "Reconnecting to the desktop…" : `Opening desktop in ${name}…`} actions={close} />;
    }
  };

  return (
    <div className="desktop-view" ref={root}>
      {client && (
        <div className="desktop-tools" role="toolbar" aria-label="Desktop controls">
          <span className="truncate">{session ? desktopLabel(session) : "Desktop"}</span>
          <div className="spacer" />
          {captured && <span className="desktop-release"><Kbd>Ctrl+Alt+G</Kbd> Release keys</span>}
          <IconButton ref={keyboard} size="sm" active={captured} aria-pressed={captured} tip={captured ? "Release keyboard · Ctrl+Alt+G" : "Send keys to the desktop"}
            icon={<Keyboard size={15} />} onMouseDown={(e) => e.preventDefault()} onClick={() => captured ? keyboard.current?.focus() : client.focus()} />
          <IconButton size="sm" tip="Send clipboard text to desktop" icon={<ClipboardPaste size={14} />}
            busy={transferring === "set"} disabled={!!transferring} onClick={() => void transfer("set")} />
          <IconButton size="sm" tip="Copy desktop clipboard text to this computer" icon={<ClipboardCopy size={14} />}
            busy={transferring === "get"} disabled={!!transferring} onClick={() => void transfer("get")} />
          <IconButton size="sm" tip={fullscreen ? "Exit full screen" : "Full screen"} icon={fullscreen ? <Minimize size={14} /> : <Fullscreen size={14} />} onClick={() => void toggleFullscreen()} />
        </div>
      )}
      <div className="desktop-screen" ref={screen} role="application" aria-label={`Desktop ${session?.name || name}`}
        aria-keyshortcuts="Control+Alt+G" onFocus={() => setCaptured(true)} onBlur={() => setCaptured(false)} />
      {shown()}
    </div>
  );
}
