import type { DockviewPanelApi } from "dockview-react";
import { useEffect, useState } from "react";
import type { WindowState } from "../api/host";

/** A covered tab stays mounted. A move to a pop-out changes its document
 * and desktop window without mounting it again. */
export function useApplicationVisible(api: DockviewPanelApi): boolean {
  const [visible, setVisible] = useState(false);
  useEffect(() => watchVisibility(api, setVisible), [api]);
  return visible;
}

export function watchVisibility(api: DockviewPanelApi, change: (visible: boolean) => void): () => void {
  const watch = () => {
    const win = api.getWindow(), doc = win.document, host = win.fleetHost;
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
