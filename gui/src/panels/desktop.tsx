import type { IDockviewPanelProps } from "dockview-react";
import { ClipboardCopy, ClipboardPaste, Fullscreen, Keyboard, Minimize, Monitor, Mouse, RotateCw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { newSession } from "../actions/instances";
import { bridge } from "../api/client";
import { host } from "../api/host";
import { desktopClipboard } from "../desktop/clipboard";
import { bindKeyboard } from "../desktop/keyboard";
import { bindPointer } from "../desktop/pointer";
import { attachDesktop, desktopURL, type Display } from "../desktop/viewer";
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
  const nativeScroll = session?.environment === "hyprland";
  const root = useRef<HTMLDivElement>(null);
  const screen = useRef<HTMLDivElement>(null);
  const keyboard = useRef<HTMLButtonElement>(null);
  const [doc, setDoc] = useState<Document>();
  const [display, setDisplay] = useState<Display>({ state: "opening" });
  const [retry, setRetry] = useState(0);
  const [focused, setFocused] = useState(false);
  const [keysLocked, setKeysLocked] = useState(false);
  const keys = useRef<ReturnType<typeof bindKeyboard> | undefined>(undefined);
  const systemKeys = doc?.defaultView?.fleetHost?.init.desktopKeyboardLock;
  const captured = focused && (!systemKeys || keysLocked);
  const [locked, setLocked] = useState(false);
  const pointer = useRef<ReturnType<typeof bindPointer> | undefined>(undefined);
  const [fullscreen, setFullscreen] = useState(false);
  const selection = useRef({ text: "" });
  const clipboard = useRef<ReturnType<typeof desktopClipboard> | undefined>(undefined);
  const [transferring, setTransferring] = useState<"get" | "set">();
  const client = display.state === "ready" ? display.client : undefined;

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
    selection.current = { text: "" };
    setFocused(false);
    const el = screen.current;
    if (!running || gen === undefined || !doc || el?.ownerDocument !== doc) {
      setDisplay({ state: "opening" });
      return;
    }
    const url = desktopURL(host.init.ws, { fleet, instance }, desktop, gen);
    return attachDesktop(el, url, {
      display: setDisplay,
      clipboard: (text) => { selection.current = { text }; },
      release: () => {
        pointer.current?.release();
        keys.current?.release();
        keyboard.current?.focus();
      },
    });
  }, [doc, running, fleet, instance, desktop, gen, retry]);

  useEffect(() => {
    if (!client) return;
    let timer: ReturnType<typeof setTimeout>;
    const focus = () => {
      clearTimeout(timer);
      timer = setTimeout(() => {
        if (api.isActive && !hasDialog() && !ui().palette) client.focus({ preventScroll: true });
      }, 0);
    };
    const sub = api.onDidActiveChange((e) => {
      if (e.isActive) return focus();
      pointer.current?.release();
      keys.current?.release();
    });
    focus();
    return () => {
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

  useEffect(() => {
    setTransferring(undefined);
    setLocked(false);
    const el = screen.current;
    if (!client || gen === undefined || !doc || el?.ownerDocument !== doc) return;
    const active = () => api.isActive && api.isVisible && !hasDialog() && !ui().palette;
    if (systemKeys) {
      keys.current = bindKeyboard(el, {
        focus: () => client.focus({ preventScroll: true }),
        active, changed: setKeysLocked,
        denied: () => notify("info", "Could not capture system shortcuts. You can still type in the desktop."),
      });
    }
    const mouse = bindPointer(el, desktopURL(host.init.ws, { fleet, instance }, desktop, gen), {
      active, nativeScroll, changed: setLocked, error: (message) => notify("error", message),
    });
    pointer.current = mouse;
    const capture = (e: KeyboardEvent) => {
      if (e.isTrusted && e.code === "KeyM" && e.ctrlKey && e.altKey && !e.metaKey && !e.shiftKey) {
        e.preventDefault();
        e.stopPropagation();
        if (!e.repeat) mouse.toggle();
      }
    };
    el.addEventListener("keydown", capture, true);
    const controls = desktopClipboard(el, {
      local: doc.defaultView?.fleetHost ?? host,
      client, selection, active, notify, busy: setTransferring,
      request: (direction, text) => bridge().call("desktop.clipboard", {
        fleet, instance, id: desktop, gen, direction, text,
      }),
    });
    clipboard.current = controls;
    return () => {
      el.removeEventListener("keydown", capture, true);
      keys.current?.dispose();
      keys.current = undefined;
      mouse.dispose();
      pointer.current = undefined;
      controls.dispose();
      clipboard.current = undefined;
    };
  }, [api, client, doc, fleet, instance, desktop, gen, nativeScroll, systemKeys]);

  const captureKeyboard = () => {
    if (keys.current) void keys.current.capture();
    else client?.focus({ preventScroll: true });
  };

  const toggleFullscreen = async () => {
    try {
      if (fullscreen) {
        await doc?.exitFullscreen();
        client?.focus({ preventScroll: true });
      } else if (keys.current) {
        await keys.current.enterFullscreen();
      } else {
        await root.current?.requestFullscreen();
        captureKeyboard();
      }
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
      {/* Reserve the toolbar before noVNC takes its first measurement. */}
      <div className="desktop-tools" style={{ visibility: client ? "visible" : "hidden" }} role="toolbar" aria-label="Desktop controls">
        <span className="truncate">{session ? desktopLabel(session) : "Desktop"}</span>
        <div className="spacer" />
        {locked ? <span className="desktop-release desktop-mouse"><Kbd>Esc</Kbd><span>Release mouse</span></span>
          : captured ? <span className="desktop-release"><Kbd>Ctrl+Alt+G</Kbd> Release keys</span>
          : focused && <span className="desktop-release">Click desktop to capture shortcuts</span>}
        <IconButton ref={keyboard} size="sm" active={captured} aria-pressed={captured} tip={captured ? "Release keyboard · Ctrl+Alt+G" : systemKeys ? "Capture keyboard and system shortcuts" : "Send keys to the desktop"}
          icon={<Keyboard size={15} />} onMouseDown={(e) => e.preventDefault()} onClick={() => captured ? keyboard.current?.focus() : captureKeyboard()} />
        <IconButton size="sm" active={locked} aria-pressed={locked} tip={locked ? "Release mouse · Esc" : "Capture mouse for 3D apps · Ctrl+Alt+M"}
          icon={<Mouse size={15} />} onMouseDown={(e) => e.preventDefault()} onClick={() => {
            client?.focus({ preventScroll: true });
            pointer.current?.toggle();
          }} />
        <IconButton size="sm" tip="Send clipboard text to desktop" icon={<ClipboardPaste size={14} />}
          busy={transferring === "set"} disabled={!!transferring} onClick={() => void clipboard.current?.transfer("set")} />
        <IconButton size="sm" tip="Copy desktop clipboard text to this computer" icon={<ClipboardCopy size={14} />}
          busy={transferring === "get"} disabled={!!transferring} onClick={() => void clipboard.current?.transfer("get")} />
        <IconButton size="sm" tip={fullscreen ? "Exit full screen" : "Full screen"} icon={fullscreen ? <Minimize size={14} /> : <Fullscreen size={14} />} onClick={() => void toggleFullscreen()} />
      </div>
      <div className="desktop-screen" ref={screen} role="application" aria-label={`Desktop ${session?.name || name}`}
        aria-keyshortcuts="Control+Alt+G Control+Alt+M Escape Control+C Control+X Control+V Control+Shift+C Control+Shift+V Meta+C Meta+X Meta+V Meta+Shift+C Meta+Shift+V"
        onFocus={() => setFocused(true)} onBlur={() => setFocused(false)} />
      {shown()}
    </div>
  );
}
