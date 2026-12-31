// What the command line asks of the window.
import { bridge, errorText } from "../api/client";
import { host, type Host } from "../api/host";
import { desktopsOf, openDesktop } from "../actions/desktops";
import { dockApi } from "../dock/dock";
import { data } from "../store/data";
import type { Ref } from "../lib/instance";
import { openPane } from "./open";
import { setPose, themeNamed } from "./pose";
import { pluginInfo, pluginIsOn, plugins, problemText } from "./store";

interface PaneAsk {
  plugin: string;
  pane?: string;
  fleet?: string;
  instance?: string;
}

const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

/** The latest of a plugin, which was perhaps just saved. */
async function latest(plugin: string): Promise<void> {
  await bridge().call("plugins.look");
  for (let i = 0; i < 50; i++) {
    const info = pluginInfo(plugin);
    if (!info?.hash || !pluginIsOn(plugin)) return;
    if (plugins().loaded[plugin]?.hash === info.hash || plugins().failed[plugin]?.hash === info.hash) return;
    await sleep(100);
  }
}

async function open({ plugin, pane, fleet, instance }: PaneAsk) {
  await latest(plugin);
  const p = openPane(plugin, pane || undefined, { ...(fleet ? { fleet } : {}), ...(instance ? { instance } : {}) });
  if (!p) throw new Error("the window is not ready");
  return p;
}

interface ShotAsk extends PaneAsk {
  theme?: string;
  width?: number;
  height?: number;
}

async function shot(a: ShotAsk): Promise<{ path: string }> {
  const theme = a.theme ? themeNamed(a.theme) : undefined;
  const p = await open(a);
  const info = pluginInfo(a.plugin);
  const problem = info && problemText(info);
  if (problem) throw new Error(problem);
  setPose(p.id, { theme, width: a.width, height: a.height });
  try {
    // What it asks for on its first render has a moment to come.
    await sleep(1200);
    const el = p.view.content.element.querySelector(".plugin-pane") ?? p.view.content.element;
    const win = el.ownerDocument.defaultView as (Window & { fleetHost?: Host }) | null;
    const r = el.getBoundingClientRect();
    const path = await (win?.fleetHost ?? host).capture(`${a.plugin}-${p.params?.["pane"] as string}`, { x: r.x, y: r.y, width: r.width, height: r.height });
    return { path };
  } finally {
    setPose(p.id, undefined);
  }
}

/** The first Watch may reach a newly opened GUI after its window is ready.
 * Only attach to the exact session on the requested daemon. */
export async function openDesktopTarget(p: Ref & { id: string; kind: string; url: string }): Promise<void> {
  const until = Date.now() + 15000;
  do {
    const conn = data().conn;
    if (conn && (conn.endpoint.kind !== p.kind || (conn.endpoint.url ?? "") !== p.url)) {
      throw new Error("The GUI is connected to another daemon. Switch to the same daemon as the TUI and try again.");
    }
    if (conn?.state === "connected" && dockApi()) {
      const d = desktopsOf(p).find((s) => s.id === p.id);
      if (d) return openDesktop(p, d);
    }
    await sleep(100);
  } while (Date.now() < until);
  throw new Error(`No running desktop with that ID was found on ${p.fleet}/${p.instance}.`);
}

const ASKS: Record<string, (p: never) => Promise<unknown>> = {
  "desktop.open": openDesktopTarget,
  "plugin.open": async (p: PaneAsk) => void (await open(p)),
  "plugin.shot": shot,
};

export function startAsks(): void {
  bridge().on<{ n: number; what: string; params: unknown }>("ask", ({ n, what, params }) => {
    const run = ASKS[what];
    (run ? run(params as never) : Promise.reject(new Error(`this GUI does not know "${what}": it is an older one`))).then(
      (result) => bridge().call("ask.answer", { n, result: result ?? null }),
      (e: unknown) => bridge().call("ask.answer", { n, error: errorText(e) }),
    ).catch(() => undefined);
  });
}
