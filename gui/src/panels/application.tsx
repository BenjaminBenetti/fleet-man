// Fleet's active instance drives the panel. The picker changes that same
// selection, while a fleet row or a restored layout leaves the last map up.
import type { IDockviewPanelProps } from "dockview-react";
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { openBrowserAt, plainShell, showLogs, startInstance } from "../actions/instances";
import { bridge, errorText } from "../api/client";
import type { Instance } from "../api/proto.gen";
import type { MapMemory } from "../application/map";
import type { Kind } from "../application/model";
import { Panel, type PanelActions } from "../application/Panel";
import type { InstanceChoice } from "../application/panel/InstancePicker";
import { situationOf } from "../application/panel/situation";
import { cleanText } from "../application/shared/clean";
import { ApplicationWatch } from "../application/streams";
import { useApplicationVisible } from "../application/visibility";
import { makeActive } from "../dock/active";
import { openShell, openWorkspaceFile } from "../dock/open";
import { displayName, isBusy, isFailed, isRunning, isStopped, parseRef, STATUS, stepLabel } from "../lib/instance";
import { useData, useFleets } from "../store/data";
import { notify, setPrefs, ui, useActiveKey, useUI } from "../store/ui";

function choice(fleet: string, i: Instance): InstanceChoice {
  return {
    fleet, key: `${fleet}/${i.name}`, name: displayName(i), word: STATUS[i.status]?.word,
    state: isRunning(i) ? "running" : isStopped(i) ? "stopped" : isFailed(i) ? "failing" : isBusy(i) ? "starting" : "unknown",
  };
}

type Correction = { kind: Kind; product?: string };

export function ApplicationPanel({ api }: IDockviewPanelProps) {
  const visible = useApplicationVisible(api);
  const conn = useData((s) => s.conn);
  const connected = useData((s) => s.bridgeUp && s.conn?.state === "connected");
  const endpoint = conn?.endpoint.key ?? "";
  const fleets = useFleets();
  const instances = useMemo(() => fleets.flatMap((f) => f.instances.map((i) => choice(f.name, i))), [fleets]);
  const active = useActiveKey();
  const last = useUI((s) => s.prefs.applicationLast[endpoint]);
  const at = instances.some((i) => i.key === active) ? active : instances.find((i) => i.key === last)?.key ?? "";
  const ref = useMemo(() => parseRef(at), [at]);
  const instance = fleets.find((f) => f.name === ref.fleet)?.instances.find((i) => i.name === ref.instance);
  const step = useData((s) => s.jobs[at]?.currentStep);
  useEffect(() => {
    if (visible && at && at !== last) setPrefs({ applicationLast: { ...ui().prefs.applicationLast, [endpoint]: at } });
  }, [visible, at, endpoint, last]);

  const key = JSON.stringify([endpoint, at]);
  const save = useCallback((memory: MapMemory) => {
    const maps = ui().prefs.applicationMaps;
    if (at && JSON.stringify(maps[key]) !== JSON.stringify(memory)) setPrefs({ applicationMaps: { ...maps, [key]: memory } });
  }, [at, key]);

  const watch = useMemo(() => new ApplicationWatch(ref), [ref, conn?.gen, instance?.containerId]);
  const watching = visible && isRunning(instance);
  useEffect(() => watching ? watch.attach(connected) : undefined, [watch, watching, connected]);
  const snapshot = useSyncExternalStore(watch.subscribe, watch.get);
  const [types, setTypes] = useState<Record<string, Map<string, Correction>>>({});
  const overrides = types[key];
  const corrected = useMemo(() => new Set(overrides?.keys()), [overrides]);
  const app = useMemo(() => !overrides?.size ? snapshot.app : {
    ...snapshot.app, nodes: snapshot.app.nodes.map((n) => {
      const t = overrides.get(n.id);
      return t ? { ...n, ...t, runtime: t.product ? undefined : n.runtime } : n;
    }),
  }, [snapshot.app, overrides]);

  const failed = (e: unknown) => notify("error", cleanText(errorText(e)));
  const act = (action: Parameters<ApplicationWatch["act"]>[0], id: string) => void watch.act(action, id).catch(failed);
  const actions: PanelActions = {
    again: () => connected ? watch.refresh() : void bridge().call("daemon.reconnect").catch(failed),
    toggleContext: watch.toggleContext, onLogs: watch.requestLogs, retryLogs: watch.retryLogs,
    startInstance: () => void startInstance(ref), showLogs: () => showLogs(ref),
    openFile: (path) => {
      if (watch.ready) { makeActive(ref); openWorkspaceFile(ref, path); }
    },
    startFile: (path) => act("start-file", path), forget: (group) => act("forget", group),
    start: (id) => act("start", id), stop: (id) => act("stop", id), restart: (id) => act("restart", id),
    can(id, action, port) {
      const n = watch.get().app.nodes.find((node) => node.id === id);
      if (!n) return false;
      if (action === "logs") return !!n.actions?.includes(action);
      if (!watch.ready) return false;
      if (action === "openPort") return !!port && port <= 65535 && !!n.published?.includes(port);
      if (action === "setKind") return true;
      // Only a native listener should fall back to the instance shell.
      if (action === "shell" && !n.shell && !watch.get().app.groups.some((g) => g.id === n.group && g.kind === "instance")) return false;
      return !!n.actions?.includes(action);
    },
    shell(id) {
      const n = watch.get().app.nodes.find((node) => node.id === id);
      if (!n || !actions.can?.(id, "shell")) return;
      if (n.shell) openShell(ref, undefined, { name: n.name, shell: n.shell });
      else plainShell(ref);
    },
    openPort(id, port) {
      if (actions.can?.(id, "openPort", port)) void openBrowserAt(ref, port).catch(failed);
    },
    setKind(id, kind, product) {
      setTypes((old) => {
        const next = new Map(old[key]);
        if (kind) next.set(id, { kind, product });
        else next.delete(id);
        return { ...old, [key]: next };
      });
    },
  };
  return <Panel key={conn?.gen} at={at} instances={instances} onInstance={(key) => makeActive(parseRef(key))}
    live={{ ...snapshot, app }} situation={situationOf(instance, snapshot, stepLabel(step))} actions={actions}
    visible={visible} memory={ui().prefs.applicationMaps[key]} onMemory={save} corrected={corrected} />;
}
