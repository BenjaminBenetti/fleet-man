// The dock panel around a plugin's pane.
import type { IDockviewPanelProps } from "dockview-react";
import { Puzzle, RotateCw, Wrench } from "lucide-react";
import { useMemo, type ReactNode } from "react";
import { Boundary } from "../dock/Boundary";
import type { PanelParams } from "../dock/dock";
import { openSettings } from "../dock/open";
import { useData } from "../store/data";
import { usePref } from "../store/ui";
import { Button, Empty, Spinner } from "../ui/basic";
import { Loading } from "../ui/overlay";
import { fixPlugin } from "./agent";
import { PaneContext } from "./pane";
import { poseStyle, usePose } from "./pose";
import { describe, paneComponent, problemText, reloadPlugin, reportError, turnPlugin, usePlugins, type PluginInfo } from "./store";

type Props = IDockviewPanelProps<PanelParams["plugin"]>;

export function PluginPanel({ params, api }: Props) {
  const ready = usePlugins((s) => s.ready);
  const info = usePlugins((s) => s.list.find((p) => p.id === params.plugin));
  const loaded = usePlugins((s) => s.loaded[params.plugin]);
  const failed = usePlugins((s) => s.failed[params.plugin]);
  const off = usePref("pluginsOff")[params.plugin];
  const spec = info?.panes.find((p) => p.id === params.pane);
  const pose = usePose((s) => s[api.id]);
  const theme = pose?.theme;
  const context = useMemo(() => spec && { plugin: params.plugin, spec, fleet: params.fleet, instance: params.instance, api, theme }, [spec, params.plugin, params.fleet, params.instance, api, theme]);
  const close = <Button onClick={() => api.close()}>Close</Button>;

  if (!ready) return <Loading what="plugins" />;
  if (!info) return <Empty icon={<Puzzle size={20} />} title={`There is no plugin ${params.plugin}`} actions={close}>Its folder is gone.</Empty>;
  if (off) return <Empty icon={<Puzzle size={20} />} title={`${info.name} is turned off`} actions={<>{close}<Button variant="primary" onClick={() => turnPlugin(info.id, true)}>Turn on</Button></>} />;
  if (!spec || !context) return <Empty icon={<Puzzle size={20} />} title={`${info.name} has no pane ${params.pane}`} actions={close} />;

  const broken = info.errors.length > 0 || failed;
  const Pane = paneComponent(loaded, spec);
  if (!loaded || !Pane) return broken ? <Broken info={info} /> : <div className="pane-note"><Spinner /> Loading {info.name}…</div>;
  return (
    <div className="plugin-pane" style={pose && poseStyle(pose)}>
      {broken && (
        <div className="plugin-strip">
          <span className="grow truncate" data-tip={problemText(info)}>The latest version does not work: {info.errors[0]?.text ?? failed?.message}</span>
          <Fix id={info.id} />
        </div>
      )}
      <style>{loaded.css}</style>
      <div className="plugin-body">
        <PaneContext.Provider value={context}>
          <Boundary key={loaded.n} onError={(e) => void reportError(info.id, e, spec.id)} broken={(e, retry) => <Threw info={info} pane={spec.title} error={e} retry={retry} />}>
            <Pane fleet={params.fleet} instance={params.instance} />
          </Boundary>
        </PaneContext.Provider>
      </div>
    </div>
  );
}

function Fix({ id, problem }: { id: string; problem?: string }) {
  const agent = useData((s) => s.app?.agent);
  if (!agent) return null;
  return <Button size="sm" icon={<Wrench size={13} />} onClick={() => fixPlugin(id, problem)}>Fix with agent</Button>;
}

function Report({ title, text, children }: { title: string; text: string; children: ReactNode }) {
  return (
    <div className="plugin-broken">
      <h3>{title}</h3>
      <pre className="selectable">{text}</pre>
      <div className="row">{children}</div>
    </div>
  );
}

function Broken({ info }: { info: PluginInfo }) {
  return (
    <Report title={`${info.name} does not work`} text={problemText(info)}>
      <Fix id={info.id} />
      <Button size="sm" icon={<RotateCw size={13} />} onClick={() => reloadPlugin(info.id)} disabled={!info.hash}>Load again</Button>
      <Button size="sm" onClick={() => openSettings("plugins")}>Plugins</Button>
    </Report>
  );
}

function Threw({ info, pane, error, retry }: { info: PluginInfo; pane: string; error: Error; retry: () => void }) {
  return (
    <Report title={`${pane} broke`} text={error.message}>
      <Fix id={info.id} problem={`The pane "${pane}" throws: ${describe(error).stack}`} />
      <Button size="sm" onClick={retry}>Try again</Button>
    </Report>
  );
}
