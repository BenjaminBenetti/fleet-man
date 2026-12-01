// What the command line asks of the window (`fleet gui plugin`).
import { bridge, errorText } from "../api/client";
import { host, type Host } from "../api/host";
import { openPane } from "./open";
import { plugins } from "./store";

interface PaneAsk {
  plugin: string;
  pane?: string;
  fleet?: string;
  instance?: string;
}

const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

async function open({ plugin, pane, fleet, instance }: PaneAsk) {
  // One that was just saved is not here yet.
  for (let i = 0; i < 30 && !plugins().loaded[plugin]; i++) await sleep(100);
  const p = openPane(plugin, pane || undefined, { ...(fleet ? { fleet } : {}), ...(instance ? { instance } : {}) });
  if (!p) throw new Error("the window is not ready");
  return p;
}

async function shot(a: PaneAsk): Promise<{ path: string }> {
  const p = await open(a);
  // What it asks for on its first render has a moment to come.
  await sleep(1200);
  const el = p.view.content.element;
  const win = el.ownerDocument.defaultView as (Window & { fleetHost?: Host }) | null;
  const r = el.getBoundingClientRect();
  const path = await (win?.fleetHost ?? host).capture(`${a.plugin}-${p.params?.["pane"] as string}`, { x: r.x, y: r.y, width: r.width, height: r.height });
  return { path };
}

const ASKS: Record<string, (p: never) => Promise<unknown>> = {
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
