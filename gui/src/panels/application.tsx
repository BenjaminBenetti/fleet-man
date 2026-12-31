// Fleet's active instance drives the panel. The picker changes that same
// selection, while a fleet row or a restored layout leaves the last map up.
import type { IDockviewPanelProps } from "dockview-react";
import { useCallback, useEffect, useMemo, useSyncExternalStore } from "react";
import { openBrowserAt, showLogs, startInstance } from "../actions/instances";
import { bridge } from "../api/client";
import type { Instance } from "../api/proto.gen";
import { HistoryProvider } from "../application/history";
import type { MapMemory } from "../application/map";
import { Panel, type PanelActions } from "../application/Panel";
import type { InstanceChoice } from "../application/panel/InstancePicker";
import { situationOf } from "../application/panel/situation";
import { hasPage } from "../application/shared/words";
import { applicationError, ApplicationWatch, canForward } from "../application/streams";
import { PanelDocument, useApplicationWindow } from "../application/visibility";
import { makeActive } from "../dock/active";
import { openShell, openWorkspaceFile } from "../dock/open";
import { displayName, isBusy, isFailed, isRunning, isStopped, parseRef, STATUS, stepLabel } from "../lib/instance";
import { useData, useFleets } from "../store/data";
import { notify, setPrefs, ui, useActiveKey, useUI } from "../store/ui";

const failed = (e: unknown) => notify("error", applicationError(e));

function choice(fleet: string, i: Instance): InstanceChoice {
  return {
    fleet, key: `${fleet}/${i.name}`, containerId: i.containerId, name: displayName(i), word: STATUS[i.status]?.word,
    state: isRunning(i) ? "running" : isStopped(i) ? "stopped" : isFailed(i) ? "failing" : isBusy(i) ? "starting" : "unknown",
  };
}

export function ApplicationPanel({ api }: IDockviewPanelProps) {
  const { visible, doc } = useApplicationWindow(api);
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

  // A stopped instance can come back with the same container ID. End its
  // watch even if a refresh is still pending, so Start stays available.
  const running = isRunning(instance);
  const viewer = useMemo(() => ({ ...ref, target: { gen: conn?.gen ?? 0, containerId: instance?.containerId } }),
    [ref, conn?.gen, instance?.containerId]);
  const watch = useMemo(() => new ApplicationWatch(viewer), [viewer, running]);
  const watching = visible && running;
  useEffect(() => watching ? watch.attach(connected) : undefined, [watch, watching, connected]);
  const snapshot = useSyncExternalStore(watch.subscribe, watch.get);
  const telemetry = snapshot.sources.telemetry;
  const collect = useCallback((on: boolean) => void watch.setTelemetry(on).catch(failed), [watch]);
  const reading = watching && connected && watch.ready;
  // A daemon with the history flag retains its bounded store when collection
  // stops. Older daemons clear it and don't support reading while off.
  const readable = !!telemetry && (telemetry !== "off" || snapshot.sources.hasTraces !== undefined);
  const history = useMemo(() => readable ? { ref: viewer, active: reading, live: telemetry !== "off" } : undefined,
    [viewer, reading, readable, telemetry]);
  const token = (id: string) => snapshot.app.nodes.find((n) => n.id === id)?.actionToken;
  const act = (action: "start" | "stop" | "restart", id: string) => void watch.act(action, id, { actionToken: token(id) }).catch(failed);
  const actions: PanelActions = {
    again: () => connected ? watch.refresh() : void bridge().call("daemon.reconnect").catch(failed),
    toggleContext: watch.toggleContext, onLogs: watch.requestLogs, retryLogs: watch.retryLogs,
    collectTelemetry: reading && telemetry ? collect : undefined,
    startInstance: () => void startInstance(ref), showLogs: () => showLogs(ref),
    openFile: (path) => {
      if (watch.ready) { makeActive(ref); openWorkspaceFile(ref, path); }
    },
    startFile: (path) => void watch.act("start-file", path).catch(failed),
    forget: (group) => void watch.act("forget", group).catch(failed),
    startCluster(name) {
      const cluster = snapshot.sources.clusters?.find((c) => c.name === name && c.canStart);
      if (cluster) void watch.act("start-cluster", cluster.name, { actionToken: cluster.actionToken }).catch(failed);
    },
    start: (id) => act("start", id), stop: (id) => act("stop", id), restart: (id) => act("restart", id),
    can(id, action, port) {
      const n = watch.get().app.nodes.find((node) => node.id === id);
      if (!n) return false;
      if (action === "logs") return !!n.actions?.includes(action) || !!(n.telemetry && history);
      if (!watch.ready) return false;
      if (action === "openPort") return !!port && port <= 65535 && (!!n.published?.includes(port) ||
        watch.get().forwards.some((f) => f.node === id && f.port === port && f.instancePort));
      if (action === "forwardPort") return !!port && canForward(n, port);
      if (action === "setKind") return !!n.actions?.includes("set-kind");
      // Only a native listener should fall back to the instance shell.
      if (action === "shell" && !n.shell && !watch.get().app.groups.some((g) => g.id === n.group && g.kind === "instance")) return false;
      return !!n.actions?.includes(action);
    },
    shell(id) {
      const n = snapshot.app.nodes.find((node) => node.id === id);
      if (!n || !actions.can?.(id, "shell") || watch.get().app.nodes.find((node) => node.id === id)?.actionToken !== n.actionToken) return;
      openShell(ref, undefined, { name: n.name, shell: n.shell, endpoint, containerId: viewer.target.containerId });
    },
    openPort(id, port) {
      if (!actions.can?.(id, "openPort", port)) return;
      const forward = watch.get().forwards.find((f) => f.node === id && f.port === port);
      const version = token(id);
      void openBrowserAt(ref, forward?.instancePort ?? port, {
        version: viewer.target,
        forwardedFrom: forward?.instancePort ? port : undefined,
        active: () => watch.ready && (forward ? watch.get().forwards.includes(forward)
          : watch.get().app.nodes.some((n) => n.id === id && n.actionToken === version && n.published?.includes(port))),
      }).catch(failed);
    },
    forwardPort(id, port) {
      const n = snapshot.app.nodes.find((n) => n.id === id);
      if (!n) return;
      const open = hasPage(n, port) ? () => actions.openPort!(id, port) : undefined;
      void watch.forward(id, port, n.actionToken, open).catch(failed);
    },
    closeForward: watch.closeForward,
    setKind(id, kind, product) {
      void watch.act("set-kind", id, { kind, product, actionToken: token(id) }).catch(failed);
    },
  };
  return <PanelDocument value={doc}><HistoryProvider value={history}>
    <Panel key={conn?.gen} remote={conn?.remote} at={at} instances={instances} onInstance={(key) => makeActive(parseRef(key))}
      live={snapshot} situation={situationOf(instance, snapshot, stepLabel(step))} actions={actions}
      visible={visible} memory={ui().prefs.applicationMaps[key]} onMemory={save} />
  </HistoryProvider></PanelDocument>;
}
