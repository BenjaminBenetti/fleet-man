// The settings page of the user's plugins.
import { Bot, Download, FolderOpen, Library, MoreHorizontal, Pencil, Plus, Puzzle, RotateCw, Trash2, Upload, Wrench } from "lucide-react";
import { useEffect } from "react";
import { bridge } from "../api/client";
import { copyText, host } from "../api/host";
import { exportPlugins, importPlugins } from "../dialogs/sharePlugins";
import { closePanels } from "../dock/dock";
import { createPane, editPlugin, fixPlugin, NO_AGENT } from "../plugin/agent";
import { Icon } from "../plugin/icon";
import { openPane } from "../plugin/open";
import { idProblem, problemLine, problemText, reloadPlugin, turnPlugin, usePlugins, without, type PaneSpec, type PluginInfo } from "../plugin/store";
import { useData } from "../store/data";
import { checkForUpdates, loadRegistries } from "../store/registries";
import { attempt, notify, setPrefs, ui, usePref, useUI } from "../store/ui";
import { Badge, Button, Empty, IconButton, Toggle } from "../ui/basic";
import { confirm, Loading, openMenu, prompt } from "../ui/overlay";
import { Section } from "./fleet";
import { PluginOrigin, showRegistry } from "./registries";

async function fromTemplate(): Promise<void> {
  const id = await prompt({
    title: "New plugin",
    label: "Id",
    placeholder: "my-pane",
    hint: "The folder's name. It starts as a small pane that works.",
    submit: "Create",
    validate: (v) => idProblem(v.trim()),
    run: (v) => bridge().call("plugins.new", { id: v.trim() }),
  });
  if (id) notify("success", `Created ${usePlugins.getState().dir}/${id.trim()}`);
}

async function remove(p: PluginInfo): Promise<void> {
  if (!(await confirm({ title: `Delete ${p.name}`, body: `Delete the plugin ${p.id}? Its folder moves to ${p.dir.slice(0, -p.id.length)}.trash.`, confirm: "Delete", danger: true }))) return;
  const ok = await attempt(() => bridge().call("plugins.remove", { id: p.id }).then(() => true));
  if (!ok) return;
  closePanels((kind, params) => kind === "plugin" && params["plugin"] === p.id);
  setPrefs({ pluginsOff: without(ui().prefs.pluginsOff, p.id) });
}

export function PluginsPage() {
  const agent = useData((s) => s.app?.agent);
  const home = useData((s) => s.app?.home);
  const { ready, dir, list, problem } = usePlugins();
  // Opening the page looks for updates of what came from registries, in the
  // background: once each time, however recent the last look was.
  useEffect(() => {
    loadRegistries();
    checkForUpdates();
  }, []);
  return (
    <>
      <div className="plugin-hero">
        <div className="grow">
          <h2>Plugins</h2>
          <p className="muted">Panes of your own, built by the GUI from <span className="mono selectable">{home && dir.startsWith(`${home}/`) ? `~${dir.slice(home.length)}` : dir || "~/.fleet/plugins"}</span>. They run as a part of it: they can do all that it can.</p>
        </div>
        <div className="row wrap">
          <Button icon={<Library size={14} />} tip="Install plugins from Git repositories" onClick={() => showRegistry()}>Registries…</Button>
          <Button icon={<Upload size={14} />} onClick={() => void importPlugins()}>Import…</Button>
          <Button icon={<Plus size={14} />} onClick={() => void fromTemplate()}>From template</Button>
          <Button variant="primary" icon={<Bot size={14} />} disabled={!agent} tip={agent ? `Starts ${agent} with the Fleet Admiral skill, to build it with you` : NO_AGENT} onClick={createPane}>Create pane</Button>
        </div>
      </div>
      {problem && <p className="tone-text-danger selectable">{problem}</p>}
      {!ready ? (
        <Loading what="plugins" />
      ) : list.length === 0 ? (
        <div className="section-body">
          <Empty icon={<Puzzle size={22} />} title="No plugins yet">
            Create pane starts your coding agent, which asks what you want to see and builds it.
          </Empty>
        </div>
      ) : (
        <Section id="plugins" title={`Installed (${list.length})`} actions={
          <>
            <Button size="sm" variant="ghost" icon={<Download size={13} />} onClick={() => void exportPlugins(list)}>Export all…</Button>
            <Button size="sm" variant="ghost" icon={<FolderOpen size={13} />} onClick={() => void host.openFolder(dir)}>Open folder</Button>
          </>
        }>
          {list.map((p) => <PluginRow key={p.id} p={p} agent={!!agent} />)}
        </Section>
      )}
    </>
  );
}

function PluginRow({ p, agent }: { p: PluginInfo; agent: boolean }) {
  const off = !!usePref("pluginsOff")[p.id];
  const loaded = usePlugins((s) => s.loaded[p.id]);
  const failed = usePlugins((s) => s.failed[p.id]);
  const bad = p.errors.length > 0 || !!failed;
  const [tone, word] = off ? (["neutral", "off"] as const) : bad ? (["danger", loaded ? "running the last version that works" : "does not work"] as const) : loaded ? (["success", "on"] as const) : (["warning", "loading"] as const);
  const noAgent = agent ? {} : { disabled: true, tip: NO_AGENT };
  return (
    <div className="plugin-row">
      <div className="plugin-icon"><Icon name={p.icon} size={17} /></div>
      <div className="grow">
        <div className="setting-label">
          {p.name}
          {p.version && <span className="faint">{p.version}</span>}
          <Badge tone={tone}>{word}</Badge>
        </div>
        <p className="field-hint">{[p.description, p.author && `by ${p.author}`].filter(Boolean).join(" · ") || p.id}</p>
        <PluginOrigin id={p.id} name={p.name} />
        {!off && (bad || p.warnings.length > 0) && <pre className={bad ? "plugin-problems selectable is-bad" : "plugin-problems selectable"}>{bad ? problemText(p) : p.warnings.map(problemLine).join("\n")}</pre>}
        <div className="row wrap">
          {p.panes.map((x) => <OpenButton key={x.id} p={p} x={x} off={off || !loaded} only={p.panes.length === 1} />)}
          {bad && !off && <Button size="sm" icon={<Wrench size={13} />} {...noAgent} onClick={() => fixPlugin(p.id)}>Fix with agent</Button>}
          <Button size="sm" variant="ghost" icon={<Bot size={13} />} {...noAgent} onClick={() => editPlugin(p.id)}>Edit with agent</Button>
        </div>
      </div>
      <IconButton
        tip="More"
        icon={<MoreHorizontal size={15} />}
        onClick={(e) =>
          openMenu(e.currentTarget, [
            { label: "Export…", icon: <Download size={14} />, run: () => void exportPlugins([p]) },
            { label: "Open folder", icon: <FolderOpen size={14} />, run: () => void host.openFolder(p.dir) },
            { label: "Copy path", icon: <Pencil size={14} />, run: () => void copyText(p.dir).then(() => notify("success", "Copied")) },
            { label: "Reload", icon: <RotateCw size={14} />, disabled: off || !p.hash, run: () => reloadPlugin(p.id) },
            { separator: true },
            { label: "Delete…", icon: <Trash2 size={14} />, danger: true, run: () => void remove(p) },
          ])
        }
      />
      <Toggle label={`${p.name} is on`} checked={!off} onChange={(v) => turnPlugin(p.id, v)} />
    </div>
  );
}

function OpenButton({ p, x, off, only }: { p: PluginInfo; x: PaneSpec; off: boolean; only: boolean }) {
  // A pane of a fleet or an instance opens for the active one.
  const there = useUI((s) => x.of === "app" || (x.of === "fleet" ? !!s.selection : !!s.selection && "instance" in s.selection));
  const tip = off ? undefined : there ? x.description : `Select ${x.of === "fleet" ? "a fleet" : "an instance"} first`;
  return (
    <Button size="sm" icon={<Icon name={x.icon} size={13} />} disabled={off || !there} tip={tip} onClick={() => void attempt(async () => void openPane(p.id, x.id))}>
      {only ? "Open" : x.title}
    </Button>
  );
}
