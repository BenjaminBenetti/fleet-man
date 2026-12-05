// Settings → Plugin Registries: Git repositories that offer plugins, what each
// offers, and installing one of them. What was installed is on Settings →
// Plugins, with where it came from and its updates.
import { ArrowLeft, ChevronRight, CircleArrowUp, Download, GitBranch, Library, Plus, Puzzle, RefreshCw, Search, ShieldAlert, Trash2, TriangleAlert, Undo2, X } from "lucide-react";
import { useEffect, useState } from "react";
import { bridge, errorText } from "../api/client";
import { openSettings } from "../dock/open";
import { ago, bytes } from "../lib/instance";
import { addressProblem, entryView, matchesEntry, shortCommit, updateView, type InstalledView, type LocalChanges, type RegistryEntry, type RegistryView } from "../lib/registries";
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
  // Keyed: another registry starts with its own search.
  if (shown) return <Catalog key={shown.id} reg={shown} />;
  return (
    <>
      <div className="plugin-hero">
        <div className="grow">
          <h2>Plugin Registries</h2>
          <p className="muted">Git repositories that publish Fleet plugins.</p>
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
            Add one by its Git address.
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
      title="Add registry"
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
      <Field label="Git address" error={problem} hint="HTTPS, SSH or file:/// address. Git handles sign-in; no tokens.">
        <Input data-autofocus value={url} placeholder="https://git.example.com/team/fleet-plugins.git" maxLength={2048} onValue={(v) => (setUrl(v), setProblem(""))} />
      </Field>
      <Field label="Branch (optional)">
        <Input value={branch} placeholder="Default branch" maxLength={200} onValue={setBranch} />
      </Field>
    </Dialog>
  );
}

// ---- one registry --------------------------------------------------------------------

function Catalog({ reg }: { reg: RegistryView }) {
  const [busy, setBusy] = useState(false);
  const [query, setQuery] = useState("");
  const shown = reg.plugins.filter((e) => matchesEntry(e, query));
  const filtered = query.trim() !== "";
  const back = () => useRegistries.setState({ open: undefined });
  const refresh = async () => {
    setBusy(true);
    await attempt(() => bridge().call("registries.refresh", { id: reg.id }), `Could not fetch ${reg.name}: `);
    setBusy(false);
  };
  const remove = async () => {
    const ok = await confirm({
      title: `Remove ${reg.name || reg.url}`,
      body: "Plugins installed from it stay, but get no more updates.",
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
      {reg.error && <Callout tone="danger" title={`Fetch failed ${ago(reg.errorAt)}`}><span className="selectable">{reg.error}</span>{reg.commit && <> Showing the list from {ago(reg.fetchedAt)}.</>}</Callout>}
      <KeyValue
        rows={[
          ["Source", <Copyable text={reg.url} what="Address" />],
          ["Branch", <span className="mono"><GitBranch size={12} /> {reg.trackedBranch || reg.branch || "—"}{reg.branch ? "" : " (default)"}</span>],
          ["Commit", reg.commit ? <span className="mono selectable" title={reg.commit}>{shortCommit(reg.commit)}</span> : "not fetched"],
          ["Fetched", reg.fetchedAt ? ago(reg.fetchedAt) : "never"],
          ["Trust", reg.trusted ? "Trusted" : "Asked at first install"],
        ]}
      />
      <Section
        id="registry-plugins"
        title={filtered ? `Plugins (${shown.length} of ${reg.plugins.length})` : `Plugins (${reg.plugins.length})`}
        actions={reg.plugins.length > 0 && <SearchBox label={`Search ${reg.name || "this registry"}`} value={query} onValue={setQuery} />}
      >
        {reg.plugins.length === 0 ? (
          <p className="muted">No plugins yet.</p>
        ) : shown.length === 0 ? (
          <p className="muted registry-no-match">
            No plugins match “{query.trim()}”. <button type="button" className="link" onClick={() => setQuery("")}>Clear search</button>
          </p>
        ) : (
          shown.map((e) => <EntryRow key={e.id} reg={reg} e={e} />)
        )}
      </Section>
    </>
  );
}

/** Filters a registry's plugins as one types; Escape or the button clears it. */
function SearchBox({ label, value, onValue }: { label: string; value: string; onValue: (v: string) => void }) {
  return (
    <span className="search-box registry-search" role="search">
      <Search size={14} />
      <Input
        aria-label={label}
        placeholder="Search plugins"
        value={value}
        maxLength={200}
        onValue={onValue}
        onKeyDown={(e) => {
          if (e.key === "Escape" && value) {
            e.stopPropagation();
            onValue("");
          }
        }}
      />
      {value && <IconButton size="sm" tip="Clear search" icon={<X size={13} />} onClick={() => onValue("")} />}
    </span>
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
          <Badge tone={v.tone} tip={v.state === "edited" ? "Discard local changes on Plugins to update" : undefined}>{v.text}</Badge>
        </div>
        <p className="field-hint">{[e.description, e.author && `by ${e.author}`].filter(Boolean).join(" · ") || e.id}</p>
        {e.problem && <p className={e.state === "invalid" ? "field-hint tone-text-danger selectable" : "field-hint selectable"}>{e.problem}</p>}
        {open && (
          <KeyValue
            rows={[
              ["Id", <span className="mono selectable">{e.id}</span>],
              ["Folder", <span className="mono selectable">.fleet/plugins/{e.id}</span>],
              ["Version", e.version || "—"],
              ["Plugin API", e.api ? `${e.api}${e.state === "incompatible" ? " (needs a newer Fleet)" : ""}` : "—"],
              !!e.panes?.length && ["Panes", e.panes.map((p) => p.title).join(", ")],
              ["Files", `${e.files} · ${bytes(e.size)}`],
              ["Revision", <span className="mono selectable" title={reg.commit}>{shortCommit(reg.commit)}{e.tree ? ` · tree ${shortCommit(e.tree)}` : ""}</span>],
              mine && ["Installed", mine.registry === reg.id ? `${mine.version} at ${shortCommit(mine.commit)}, ${ago(mine.installedAt)}` : `From ${mine.registryName} (${mine.url})`],
            ]}
          />
        )}
        <div className="row wrap">
          {v.canInstall && <Button size="sm" variant="primary" icon={<Download size={13} />} busy={busy} onClick={() => void run(() => installEntry(reg, e))}>Install</Button>}
          {v.state === "update" && mine && <Button size="sm" variant="primary" icon={<CircleArrowUp size={13} />} busy={busy} onClick={() => void run(() => updatePlugin(mine, e.name))}>Update to {e.version}</Button>}
          {v.state === "edited" && mine?.local === "changed" && <Button size="sm" variant="ghost" icon={<Undo2 size={13} />} onClick={() => void discardChanges(mine, e.name)}>Discard local changes</Button>}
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
          <p><ShieldAlert size={14} /> Plugins are not sandboxed: they get the app's full access to your files, fleets and network.</p>
          <p>Source: <b>{reg.name}</b> <span className="mono">{reg.url}</span>. Fleet asks once per registry.</p>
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

/**
 * Puts a plugin back as it was installed, once the user confirms what they
 * were shown: the backend refuses if the plugin changed since.
 */
export async function discardChanges(v: InstalledView, name: string): Promise<void> {
  const c = await attempt(() => bridge().call<LocalChanges>("registries.changes", { plugin: v.plugin }), `Cannot discard changes to ${name}: `);
  if (!c || !(await confirmDiscard(c, name))) return;
  const done = await attempt(() => bridge().call<{ version: string }>("registries.discard", { plugin: c.plugin, token: c.token }), `Could not discard changes to ${name}: `);
  if (done) notify("success", `Restored ${name} ${done.version}. The edited copy is in .trash.`);
}

/** Asks before discarding: neither Enter nor a click beside it confirms. */
function confirmDiscard(c: LocalChanges, name: string): Promise<boolean> {
  return new Promise((resolve) =>
    openDialog((close) => {
      const done = (ok: boolean) => (close(), resolve(ok));
      return (
        <Dialog
          title={`Discard local changes to ${name}?`}
          size="sm"
          tone="danger"
          icon={<TriangleAlert size={18} />}
          deliberate
          onClose={() => done(false)}
          footer={
            <>
              <Button variant="ghost" onClick={() => done(false)}>Cancel</Button>
              <Button variant="danger" onClick={() => done(true)}>Discard changes</Button>
            </>
          }
        >
          <div className="prose">
            <p>Restores {name} {c.version} as installed from <b>{c.registryName}</b>. Your edits are replaced ({c.why}); the edited copy goes to .trash.</p>
            <p>Plugin data is kept. No newer version is installed.</p>
          </div>
        </Dialog>
      );
    }),
  );
}

// ---- on Settings → Plugins ---------------------------------------------------------------

/** A plugin of a registry that is not listed as a plugin, as its plugin.json is gone: no panes, no switch, just its changes to discard. */
export function UnlistedRow({ v }: { v: InstalledView }) {
  return (
    <div className="plugin-row">
      <div className="plugin-icon"><Puzzle size={17} /></div>
      <div className="grow">
        <div className="setting-label">
          {v.plugin}
          <span className="faint">{v.version}</span>
          <Badge tone="danger">not loaded</Badge>
        </div>
        <p className="field-hint">Fleet cannot load it as it is.</p>
        <PluginOrigin id={v.plugin} name={v.plugin} />
      </div>
    </div>
  );
}

/** Where an installed plugin came from, its update, and its local changes. */
export function PluginOrigin({ id, name }: { id: string; name: string }) {
  const ready = useRegistries((s) => s.ready);
  const v = useRegistries((s) => s.snap.installed[id]);
  const checking = useRegistries((s) => s.snap.checking);
  const [busy, setBusy] = useState(false);
  // Until the bridge tells, where it came from is not known.
  if (!ready) return null;
  if (!v) return <p className="field-hint plugin-origin" data-tip="Not from a registry: no updates">Local plugin</p>;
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
        <Badge tone={u.tone}>{u.text}</Badge>
        {u.update !== "none" && (
          <Button
            size="sm"
            variant="primary"
            icon={<CircleArrowUp size={13} />}
            busy={busy}
            disabled={u.update === "blocked"}
            tip={u.update === "blocked" ? "Discard local changes first" : undefined}
            onClick={() => void (setBusy(true), updatePlugin(v, name).finally(() => setBusy(false)))}
          >
            Update to {v.update.version}
          </Button>
        )}
        {u.canDiscard && <Button size="sm" variant="ghost" icon={<Undo2 size={13} />} onClick={() => void discardChanges(v, name)}>Discard local changes</Button>}
      </div>
      {u.detail && <p className="field-hint selectable">{u.detail}</p>}
    </div>
  );
}
