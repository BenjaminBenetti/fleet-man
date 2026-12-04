// Settings → Plugin Registries: Git repositories that offer plugins, what each
// offers, and installing one of them. What was installed is on Settings →
// Plugins, with where it came from and its updates.
import { ArrowLeft, ChevronRight, CircleArrowUp, Download, GitBranch, Library, Plus, Puzzle, RefreshCw, ShieldAlert, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { bridge, errorText } from "../api/client";
import { openSettings } from "../dock/open";
import { ago, bytes } from "../lib/instance";
import { addressProblem, entryView, shortCommit, updateView, type InstalledView, type RegistryEntry, type RegistryView } from "../lib/registries";
import { Icon } from "../plugin/icon";
import { imported, usePlugins, without } from "../plugin/store";
import { loadRegistries, useRegistries } from "../store/registries";
import { attempt, notify, openDialog, setPrefs, ui } from "../store/ui";
import { Badge, Button, Callout, Copyable, Empty, Field, IconButton, Input, KeyValue } from "../ui/basic";
import { confirm, Dialog, Loading } from "../ui/overlay";
import { Section } from "./fleet";

/** Opens Settings → Plugin Registries, on a registry's plugins when given. */
export function showRegistry(id?: string): void {
  useRegistries.setState({ open: id });
  openSettings("registries");
}

export function RegistriesPage() {
  const { ready, snap, open } = useRegistries();
  useEffect(loadRegistries, []);
  const shown = open ? snap.registries.find((r) => r.id === open) : undefined;
  if (shown) return <Catalog reg={shown} />;
  return (
    <>
      <div className="plugin-hero">
        <div className="grow">
          <h2>Plugin Registries</h2>
          <p className="muted">
            Git repositories that offer plugins in <span className="mono">.fleet/plugins</span>. Fleet lists what one offers and installs a plugin when you ask; it looks for updates of
            those every four hours and when you open Plugins, and never installs one by itself.
          </p>
        </div>
        <div className="row wrap">
          <Button icon={<Puzzle size={14} />} onClick={() => openSettings("plugins")}>Installed plugins</Button>
          <Button variant="primary" icon={<Plus size={14} />} onClick={() => void addRegistry()}>Add registry…</Button>
        </div>
      </div>
      {snap.problem && <p className="tone-text-danger selectable">{snap.problem}</p>}
      {!ready ? (
        <Loading what="registries" />
      ) : snap.registries.length === 0 ? (
        <div className="section-body">
          <Empty icon={<Library size={22} />} title="No registries yet" actions={<Button variant="primary" icon={<Plus size={14} />} onClick={() => void addRegistry()}>Add registry…</Button>}>
            Add one by the Git address of a repository that has a <span className="mono">.fleet/registry.json</span>, such as your team's.
          </Empty>
        </div>
      ) : (
        <Section id="registries" title={`Registries (${snap.registries.length})`}>
          {snap.registries.map((r) => <RegistryRow key={r.id} reg={r} />)}
        </Section>
      )}
    </>
  );
}

function RegistryRow({ reg }: { reg: RegistryView }) {
  const all = useRegistries((s) => s.snap.installed);
  const installed = Object.values(all).filter((v) => v.registry === reg.id && v.update.state !== "removed");
  return (
    <button type="button" className="plugin-row registry-row" onClick={() => useRegistries.setState({ open: reg.id })}>
      <div className="plugin-icon"><Library size={17} /></div>
      <div className="grow">
        <div className="setting-label">
          {reg.name || reg.url}
          {reg.fetching && <Badge tone="info">fetching…</Badge>}
          {reg.error && <Badge tone="danger" tip={reg.error}>could not fetch</Badge>}
        </div>
        <p className="field-hint mono">{reg.url}{reg.branch ? ` · ${reg.branch}` : ""}</p>
        <p className="field-hint">
          {[`${reg.plugins.length} plugin${reg.plugins.length === 1 ? "" : "s"}`, installed.length > 0 && `${installed.length} installed`, reg.fetchedAt && `fetched ${ago(reg.fetchedAt)}`].filter(Boolean).join(" · ")}
        </p>
      </div>
      <ChevronRight size={16} className="faint" />
    </button>
  );
}

// ---- adding one -----------------------------------------------------------------------

function addRegistry(): Promise<void> {
  return new Promise((resolve) => openDialog((close) => <AddDialog onClose={() => (close(), resolve())} />));
}

function AddDialog({ onClose }: { onClose: () => void }) {
  const [url, setUrl] = useState("");
  const [branch, setBranch] = useState("");
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    const p = addressProblem(url);
    if (p) return setProblem(p);
    setBusy(true);
    setProblem("");
    try {
      const reg = await bridge().call<{ id: string; name: string }>("registries.add", { url: url.trim(), branch: branch.trim() });
      notify("success", `Added ${reg.name || url.trim()}`);
      useRegistries.setState({ open: reg.id });
      onClose();
    } catch (e) {
      setProblem(errorText(e));
      setBusy(false);
    }
  };
  return (
    <Dialog
      title="Add a plugin registry"
      icon={<Library size={18} />}
      onClose={onClose}
      onSubmit={() => void submit()}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" busy={busy} onClick={() => void submit()}>Add</Button>
        </>
      }
    >
      <Field label="Git address" error={problem} hint="https://…, ssh://…, git@host:team/plugins.git, or file:///path for one on this machine. Sign-in is git's own: an SSH key or its credential helper, never a token in the address.">
        <Input data-autofocus value={url} placeholder="https://git.example.com/team/fleet-plugins.git" maxLength={2048} onValue={(v) => (setUrl(v), setProblem(""))} />
      </Field>
      <Field label="Branch" hint="The repository's default branch unless given. A registry publishes what is merged into it.">
        <Input value={branch} placeholder="default branch" maxLength={200} onValue={setBranch} />
      </Field>
      <p className="field-hint">Adding it fetches its list of plugins. Nothing of it runs, and nothing is installed until you ask.</p>
    </Dialog>
  );
}

// ---- one registry --------------------------------------------------------------------

function Catalog({ reg }: { reg: RegistryView }) {
  const [busy, setBusy] = useState(false);
  const back = () => useRegistries.setState({ open: undefined });
  const refresh = async () => {
    setBusy(true);
    await attempt(() => bridge().call("registries.refresh", { id: reg.id }), `Could not fetch ${reg.name}: `);
    setBusy(false);
  };
  const remove = async () => {
    const ok = await confirm({
      title: `Remove ${reg.name || reg.url}`,
      body: "Fleet forgets this registry and what it fetched of it. Plugins installed from it stay as they are, and no longer update.",
      confirm: "Remove",
      danger: true,
    });
    if (!ok) return;
    if (await attempt(() => bridge().call("registries.remove", { id: reg.id }).then(() => true))) back();
  };
  return (
    <>
      <div className="row wrap registry-nav">
        <Button size="sm" variant="ghost" icon={<ArrowLeft size={13} />} onClick={back}>Plugin Registries</Button>
        <Button size="sm" variant="ghost" icon={<Puzzle size={13} />} onClick={() => openSettings("plugins")}>Installed plugins</Button>
      </div>
      <div className="plugin-hero">
        <div className="grow">
          <h2>{reg.name || reg.url}</h2>
          {reg.description && <p className="muted selectable">{reg.description}</p>}
        </div>
        <div className="row wrap">
          <Button icon={<RefreshCw size={14} />} busy={busy || reg.fetching} onClick={() => void refresh()}>Refresh</Button>
          <IconButton tip="Remove registry" icon={<Trash2 size={15} />} onClick={() => void remove()} />
        </div>
      </div>
      {reg.error && <Callout tone="danger" title={`Could not fetch it ${ago(reg.errorAt)}`}><span className="selectable">{reg.error}</span>{reg.commit && <> What is listed is of {ago(reg.fetchedAt)}.</>}</Callout>}
      <KeyValue
        rows={[
          ["Source", <Copyable text={reg.url} what="Address" />],
          ["Branch", <span className="mono"><GitBranch size={12} /> {reg.trackedBranch || reg.branch || "—"}{reg.branch ? "" : " (default)"}</span>],
          ["Commit", reg.commit ? <span className="mono selectable" title={reg.commit}>{shortCommit(reg.commit)}</span> : "not fetched"],
          ["Fetched", reg.fetchedAt ? ago(reg.fetchedAt) : "never"],
          ["Trust", reg.trusted ? "You install plugins from it" : "Asked for at the first install"],
        ]}
      />
      <Section id="registry-plugins" title={`Plugins (${reg.plugins.length})`}>
        {reg.plugins.length === 0 ? <p className="muted">It offers none: its <span className="mono">.fleet/plugins</span> has no plugin folder.</p> : reg.plugins.map((e) => <EntryRow key={e.id} reg={reg} e={e} />)}
      </Section>
    </>
  );
}

function EntryRow({ reg, e }: { reg: RegistryView; e: RegistryEntry }) {
  const snap = useRegistries((s) => s.snap);
  const locals = usePlugins((s) => s.list);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const v = entryView(e, reg, snap, new Set(locals.map((p) => p.id)));
  const mine = snap.installed[e.id];
  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    await fn();
    setBusy(false);
  };
  return (
    <div className="plugin-row">
      <div className="plugin-icon"><Icon name={e.icon} size={17} /></div>
      <div className="grow">
        <div className="setting-label">
          {e.name}
          {e.version && <span className="faint">{e.version}</span>}
          <Badge tone={v.tone}>{v.text}</Badge>
        </div>
        <p className="field-hint">{[e.description, e.author && `by ${e.author}`].filter(Boolean).join(" · ") || e.id}</p>
        {e.problem && <p className={e.state === "invalid" ? "field-hint tone-text-danger selectable" : "field-hint selectable"}>{e.problem}</p>}
        {open && (
          <KeyValue
            rows={[
              ["Id", <span className="mono selectable">{e.id}</span>],
              ["Folder", <span className="mono selectable">.fleet/plugins/{e.id}</span>],
              ["Version", e.version || "—"],
              ["Plugin API", e.api ? `${e.api}${e.state === "incompatible" ? " (this Fleet runs an older one)" : ""}` : "—"],
              !!e.panes?.length && ["Panes", e.panes.map((p) => p.title).join(", ")],
              ["Files", `${e.files} · ${bytes(e.size)}`],
              ["Revision", <span className="mono selectable" title={reg.commit}>{shortCommit(reg.commit)}{e.tree ? ` · tree ${shortCommit(e.tree)}` : ""}</span>],
              mine && ["Installed", mine.registry === reg.id ? `${mine.version} from ${shortCommit(mine.commit)}, ${ago(mine.installedAt)}` : `from ${mine.registryName} (${mine.url})`],
            ]}
          />
        )}
        <div className="row wrap">
          {v.canInstall && <Button size="sm" variant="primary" icon={<Download size={13} />} busy={busy} onClick={() => void run(() => installEntry(reg, e))}>Install</Button>}
          {v.state === "update" && mine && <Button size="sm" variant="primary" icon={<CircleArrowUp size={13} />} busy={busy} onClick={() => void run(() => updatePlugin(mine, e.name))}>Update to {e.version}</Button>}
          <Button size="sm" variant="ghost" onClick={() => setOpen(!open)}>{open ? "Hide details" : "Details"}</Button>
        </div>
      </div>
    </div>
  );
}

/** Installs a registry's plugin as it is shown; the first install from a registry asks for trust. */
async function installEntry(reg: RegistryView, e: RegistryEntry): Promise<void> {
  let trust = false;
  if (!reg.trusted) {
    trust = await confirm({
      title: `Install from ${reg.name}?`,
      body: (
        <>
          <p><ShieldAlert size={14} /> A plugin runs as a part of the Fleet GUI, with all that it can do: your files, your fleets and instances, the network. There is no sandbox.</p>
          <p>Install from <b>{reg.name}</b> (<span className="mono">{reg.url}</span>) only if you trust who publishes to it. Fleet asks once for each registry; updates are still yours to click.</p>
        </>
      ),
      confirm: "Trust and install",
    });
    if (!trust) return;
  }
  const fresh = !usePlugins.getState().list.some((p) => p.id === e.id);
  if (fresh) imported.add(e.id);
  const ok = await attempt(() => bridge().call("registries.install", { registry: reg.id, plugin: e.id, commit: reg.commit, content: e.content, trust }).then(() => true), `Could not install ${e.name}: `);
  if (fresh) imported.delete(e.id);
  if (!ok) return;
  setPrefs({ pluginsOff: without(ui().prefs.pluginsOff, e.id) });
  notify("success", `Installed ${e.name} ${e.version} from ${reg.name}`);
}

/** Updates a plugin to what its own registry offers, as it was shown: one click, no question. */
export async function updatePlugin(v: InstalledView, name: string): Promise<void> {
  const ok = await attempt(() => bridge().call("registries.update", { plugin: v.plugin, commit: v.update.commit, content: v.update.content }).then(() => true), `Could not update ${name}: `);
  if (ok) notify("success", `Updated ${name} to ${v.update.version}`);
}

// ---- on Settings → Plugins ---------------------------------------------------------------

/** Where an installed plugin came from, and its update. */
export function PluginOrigin({ id, name }: { id: string; name: string }) {
  const ready = useRegistries((s) => s.ready);
  const v = useRegistries((s) => s.snap.installed[id]);
  const checking = useRegistries((s) => s.snap.checking);
  const [busy, setBusy] = useState(false);
  // Until the bridge tells, where it came from is not known.
  if (!ready) return null;
  if (!v) return <p className="field-hint plugin-origin" data-tip="Made on this machine, or imported from a zip file: Fleet does not update it">Local plugin</p>;
  const there = v.update.state !== "removed";
  const u = updateView(v, checking);
  return (
    <div className="plugin-origin">
      <p className="field-hint">
        From{" "}
        {there ? (
          <button type="button" className="link" data-tip={`${v.url} · open its plugins`} onClick={() => showRegistry(v.registry)}>{v.registryName || v.url}</button>
        ) : (
          <span data-tip={v.url}>{v.registryName || v.url} (removed)</span>
        )}
        <span className="faint"> · {v.version} at {shortCommit(v.commit)}</span>
      </p>
      <div className="row wrap">
        <Badge tone={u.tone} tip={u.detail}>{u.text}</Badge>
        {u.canUpdate && (
          <Button size="sm" variant="primary" icon={<CircleArrowUp size={13} />} busy={busy} onClick={() => void (setBusy(true), updatePlugin(v, name).finally(() => setBusy(false)))}>Update</Button>
        )}
      </div>
      {u.detail && !u.canUpdate && u.tone !== "success" && <p className="field-hint selectable">{u.detail}</p>}
    </div>
  );
}
