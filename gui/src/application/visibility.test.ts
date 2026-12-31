import type { DockviewPanelApi } from "dockview-react";
import { expect, it, vi } from "vitest";
import { watchVisibility } from "./visibility";

function desktop() {
  const document = Object.assign(new EventTarget(), { hidden: false });
  let resolve!: (state: { visible: boolean }) => void;
  const first = new Promise<{ visible: boolean }>((r) => { resolve = r; });
  let send: ((s: { visible: boolean }) => void) | undefined;
  const fleetHost = {
    window: () => first,
    onWindowState(fn: typeof send) {
      send = fn;
      return () => { send = undefined; };
    },
  };
  return {
    document, fleetHost,
    initial(visible: boolean) { resolve({ visible }); return first; },
    show: (visible: boolean) => send?.({ visible }),
    hidePage(hidden: boolean) {
      document.hidden = hidden;
      document.dispatchEvent(new Event("visibilitychange"));
    },
  };
}

function dock(win: { document: EventTarget }, isVisible = true) {
  let tab: (() => void) | undefined, move: (() => void) | undefined;
  const api = {
    isVisible,
    getWindow: () => win,
    onDidVisibilityChange(fn: () => void) { tab = fn; return { dispose: () => { tab = undefined; } }; },
    onDidLocationChange(fn: () => void) { move = fn; return { dispose: () => { move = undefined; } }; },
  };
  const change = vi.fn<(visible: boolean) => void>();
  return {
    change, stop: watchVisibility(api as unknown as DockviewPanelApi, change),
    show(visible: boolean) { api.isVisible = visible; tab?.(); },
    move(to: typeof win) { win = to; move?.(); },
  };
}

it("requires an uncovered tab, a visible document and a visible native window", async () => {
  const win = desktop(), panel = dock(win, false);
  await win.initial(true);
  expect(panel.change).toHaveBeenLastCalledWith(false);
  panel.show(true);
  expect(panel.change).toHaveBeenLastCalledWith(true);
  win.show(false);
  expect(panel.change).toHaveBeenLastCalledWith(false);
  win.hidePage(true);
  win.show(true);
  expect(panel.change).toHaveBeenLastCalledWith(false);
  win.hidePage(false);
  expect(panel.change).toHaveBeenLastCalledWith(true);
  panel.show(false);
  expect(panel.change).toHaveBeenLastCalledWith(false);
  panel.stop();
});

it("ignores late state replies and changes in other windows after a move", async () => {
  const main = desktop(), popout = desktop(), panel = dock(main);
  main.show(false);
  await main.initial(true);
  expect(panel.change).toHaveBeenLastCalledWith(false);
  panel.move(popout);
  popout.show(true);
  main.show(false);
  main.hidePage(true);
  expect(panel.change).toHaveBeenLastCalledWith(true);
  panel.move(main);
  await popout.initial(true);
  popout.show(true);
  popout.hidePage(false);
  expect(panel.change).toHaveBeenLastCalledWith(false);
  panel.stop();
  panel.change.mockClear();
  main.hidePage(false);
  main.show(true);
  panel.show(true);
  panel.move(popout);
  expect(panel.change).not.toHaveBeenCalled();
});

it("falls back to document visibility in a browser pop-out without a preload", async () => {
  const main = desktop(), browser = desktop(), panel = dock(main);
  panel.move({ document: browser.document });
  await main.initial(false);
  expect(panel.change).toHaveBeenLastCalledWith(true);
  browser.hidePage(true);
  expect(panel.change).toHaveBeenLastCalledWith(false);
  panel.stop();
});
