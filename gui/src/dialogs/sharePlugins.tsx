// Plugins as files to share.
import { Upload } from "lucide-react";
import { useState } from "react";
import { bridge, errorText } from "../api/client";
import { host } from "../api/host";
import { bytes } from "../lib/instance";
import { Icon } from "../plugin/icon";
import { idProblem, imported, pluginInfo, problemLine, usePlugins, without, type PluginInfo, type Problem } from "../plugin/store";
import { attempt, notify, openDialog, setPrefs, ui } from "../store/ui";
import { Button, Callout, CheckBox, Field, Input } from "../ui/basic";
import { Dialog } from "../ui/overlay";

const FILTERS = [{ name: "Fleet plugins", extensions: ["zip"] }];

/** A plugin of a file (internal/gui/plugins). */
interface Shared extends Pick<PluginInfo, "id" | "name" | "description" | "version" | "author" | "icon" | "panes"> {
  folder: string;
  files: number;
  size: number;
  errors: Problem[];
}

export async function exportPlugins(list: Pick<PluginInfo, "id" | "name" | "version">[]): Promise<void> {
  const one = list.length === 1 ? list[0] : undefined;
  const name = one ? [one.id, one.version?.replace(/[^\w.+-]+/g, "-")].filter(Boolean).join("-") : "plugins";
  const path = await host.savePath(`${name}.fleet-plugin.zip`, FILTERS);
  if (!path) return;
  const ok = await attempt(() => bridge().call("plugins.export", { ids: list.map((p) => p.id), path }).then(() => true), "Could not export: ");
  if (ok) notify("success", `Exported ${one ? one.name : `${list.length} plugins`} to ${path}`);
}

export async function importPlugins(): Promise<void> {
  const [path] = await host.pick({ title: "Import plugins", filters: FILTERS });
  if (!path) return;
  const list = await attempt(() => bridge().call<Shared[]>("plugins.inspect", { path }), "Could not import: ");
  if (list) openDialog((close) => <ImportDialog path={path} list={list} onClose={close} />);
}

interface Row {
  on: boolean;
  id: string;
}

function ImportDialog({ path, list, onClose }: { path: string; list: Shared[]; onClose: () => void }) {
  const [rows, setRows] = useState<Row[]>(list.map((p) => ({ on: !p.errors.length, id: p.id })));
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const here = usePlugins((s) => s.list);
  const many = list.length > 1;
  const set = (i: number, r: Partial<Row>) => setRows(rows.map((x, j) => (j === i ? { ...x, ...r } : x)));
  const picked = rows.filter((r) => r.on);
  const idError = (r: Row) => idProblem(r.id) || (picked.filter((x) => x.id === r.id).length > 1 ? "Two plugins cannot have the same id" : "");
  const ready = picked.length > 0 && !picked.some(idError) && !busy;

  const submit = async () => {
    if (!ready) return;
    setBusy(true);
    setProblem("");
    const fresh = picked.filter((r) => !pluginInfo(r.id));
    for (const r of fresh) imported.add(r.id);
    try {
      await bridge().call("plugins.import", { path, picks: rows.flatMap((r, i) => (r.on ? [{ folder: list[i]!.folder, id: r.id }] : [])) });
    } catch (e) {
      setBusy(false);
      return setProblem(errorText(e));
    } finally {
      for (const r of fresh) imported.delete(r.id);
    }
    // One of that id may have been off before it was deleted.
    setPrefs({ pluginsOff: fresh.reduce((off, r) => without(off, r.id), ui().prefs.pluginsOff) });
    const i = rows.findIndex((r) => r.on);
    notify("success", `Imported ${picked.length === 1 ? list[i]!.name : `${picked.length} plugins`}`);
    onClose();
  };

  return (
    <Dialog
      title={many ? "Import plugins" : `Import ${list[0]!.name}`}
      subtitle={path}
      icon={<Upload size={18} />}
      onClose={onClose}
      onSubmit={() => void submit()}
      deliberate
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!ready} onClick={() => void submit()}>{many && picked.length > 1 ? `Import ${picked.length}` : "Import"}</Button>
        </>
      }
    >
      <Callout tone="warning" title="Import only what you trust">A plugin runs as a part of the app and can do all that you can: change your fleets, run commands in instances and use the network.</Callout>
      {list.map((p, i) => {
        const r = rows[i]!;
        const old = here.find((x) => x.id === r.id);
        return (
          <div key={p.folder} className="plugin-import">
            <div className="plugin-icon"><Icon name={p.icon} size={17} /></div>
            <div className="grow">
              <div className="setting-label">
                {many ? <CheckBox checked={r.on} disabled={p.errors.length > 0} onChange={(on) => set(i, { on })}>{p.name}</CheckBox> : p.name}
                {p.version && <span className="faint">{p.version}</span>}
              </div>
              {(p.description || p.author) && <p className="field-hint">{[p.description, p.author && `by ${p.author}`].filter(Boolean).join(" · ")}</p>}
              <p className="field-hint">{[`${p.panes.length === 1 ? "Pane" : "Panes"}: ${p.panes.map((x) => x.title).join(", ")}`, p.files === 1 ? "1 file" : `${p.files} files`, bytes(p.size)].join(" · ")}</p>
              {p.errors.length > 0 ? (
                <pre className="plugin-problems selectable is-bad">{p.errors.map(problemLine).join("\n")}</pre>
              ) : (
                r.on && (
                  <Field label="Id" error={idError(r)} hint={old ? `Replaces the ${old.name}${old.version ? ` ${old.version}` : ""} you have, which moves to the trash folder. What it stored stays.` : "The name of its folder"}>
                    <Input className="mono" value={r.id} onValue={(id) => set(i, { id: id.trim() })} />
                  </Field>
                )
              )}
            </div>
          </div>
        );
      })}
      {problem && <p className="field-error selectable">{problem}</p>}
    </Dialog>
  );
}
