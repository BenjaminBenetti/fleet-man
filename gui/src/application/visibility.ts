import type { DockviewPanelApi } from "dockview-react";
import { createContext, useContext, useEffect, useEffectEvent, useLayoutEffect, useState, type RefObject } from "react";
import type { WindowState } from "../api/host";

/** A covered tab stays mounted. A move to a pop-out changes its document
 * and desktop window without mounting it again. */
const Location = createContext<Document | undefined>(undefined);
export const PanelDocument = Location.Provider;
export const usePanelDocument = () => useContext(Location);

/** A ResizeObserver created by a pop-out stops delivering once it closes,
 * even when its element has already moved back to the main window. */
export function usePanelResize(ref: RefObject<HTMLElement | null>, measure: (el: HTMLElement) => void) {
  const doc = usePanelDocument();
  const read = useEffectEvent(measure);
  useLayoutEffect(() => {
    const el = ref.current!;
    const Observer = el.ownerDocument.defaultView?.ResizeObserver ?? ResizeObserver;
    const observer = new Observer(() => read(el));
    observer.observe(el);
    read(el);
    return () => observer.disconnect();
  }, [doc, ref]);
}

export function useApplicationWindow(api: DockviewPanelApi) {
  const [visible, setVisible] = useState(false);
  const [doc, setDoc] = useState<Document>();
  useEffect(() => watchVisibility(api, setVisible, setDoc), [api]);
  return { visible, doc };
}

export function watchVisibility(api: DockviewPanelApi, change: (visible: boolean) => void, moved?: (doc: Document) => void): () => void {
  const watch = () => {
    const win = api.getWindow(), doc = win.document, host = win.fleetHost;
    moved?.(doc);
    let shown: boolean | undefined;
    const update = () => change(api.isVisible && !doc.hidden && !!shown);
    const state = (s?: WindowState) => {
      shown = s?.visible !== false;
      update();
    };
    const tab = api.onDidVisibilityChange(update);
    doc.addEventListener("visibilitychange", update);
    const off = host?.onWindowState(state);
    // A window event, move or unmount can beat the first IPC reply. Browser
    // pop-outs have no preload, so document visibility alone suffices there.
    const initial = (s?: WindowState) => {
      if (shown === undefined) state(s);
    };
    if (host) {
      if (!api.isVisible || doc.hidden) update();
      void host.window("state").then(initial, () => initial());
    } else state();
    return () => {
      shown = false;
      tab.dispose();
      doc.removeEventListener("visibilitychange", update);
      if (!win.closed) off?.();
    };
  };
  let stop = watch();
  const move = api.onDidLocationChange(() => {
    stop();
    stop = watch();
  });
  return () => {
    move.dispose();
    stop();
  };
}
