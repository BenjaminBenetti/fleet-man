import { CheckCircle2, CircleX, Download, KeyRound, Sparkles, TriangleAlert, WandSparkles } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { bridge, errorText } from "../api/client";
import { host } from "../api/host";
import { leave } from "../dock/dock";
import { openLocal } from "../dock/open";
import { LocalCommand } from "../panels/simple";
import { useData, type CopyRequest, type HostKeyPrompt } from "../store/data";
import { aiInstallTool, installTool, requirementsMet, terminalEnded, useInstalls, type InstallTerminal } from "../lib/installs";
import { attempt, notify, setPrefs, usePref, useUI } from "../store/ui";
import { Badge, Button, KeyValue, Spinner } from "../ui/basic";
import { Dialog, Loading } from "../ui/overlay";
import { Markdown } from "../ui/Markdown";

/** What the daemon or an instance asks; one at a time, over everything. */
export function Overlays() {
  const notes = useData((s) => s.releaseNotes);
  const key = useData((s) => s.hostKey);
  const copies = useData((s) => s.copyRequests);
  const app = useData((s) => s.app);
  const welcomed = usePref("welcomed");
  const welcoming = usePref("welcomePending");
  const doc = useUI((s) => s.activeDoc);
  let body;
  if ((app?.firstRun || welcoming) && !welcomed) body = <FirstRun />;
  else if (notes) body = <ReleaseNotes version={notes.version} body={notes.body} />;
  else if (key) body = <HostKey key={key.id} p={key} />;
  else if (copies[0]) body = <CopyConfirm key={copies[0].id} r={copies[0]} more={copies.length - 1} />;
  if (!body) return null;
  return createPortal(<div className="overlay-top">{body}</div>, doc.defaultView ? doc.body : document.body);
}

function ReleaseNotes({ version, body }: { version: string; body: string }) {
  const close = () => void bridge().call("releaseNotes.dismiss").catch((e: unknown) => notify("error", errorText(e)));
  return (
    <Dialog title={`Fleet updated to ${version}`} icon={<Sparkles size={18} />} size="lg" onClose={close} onSubmit={close} footer={<Button variant="primary" data-autofocus onClick={close}>Continue</Button>}>
      <Markdown text={body} />
    </Dialog>
  );
}

function HostKey({ p }: { p: HostKeyPrompt }) {
  const git = p.origin === "git";
  const first = p.key.keys[0];
  const others = p.key.keys.slice(1);
  const answer = (accept: boolean) => void attempt(() => bridge().call("hostKey.respond", { id: p.id, accept }));
  return (
    <Dialog
      title={`Unknown SSH host key for ${p.key.name}`}
      icon={<KeyRound size={18} />}
      tone="danger"
      deliberate
      onClose={() => !p.busy && answer(false)}
      footer={
        <>
          {p.queued > 0 && <span className="muted">{p.queued} more queued</span>}
          <span className="spacer" />
          <Button onClick={() => answer(false)} disabled={p.busy}>Reject</Button>
          <Button variant="primary" busy={p.busy} onClick={() => answer(true)}>{git ? "Accept and retry clone" : "Accept"}</Button>
        </>
      }
    >
      <p>
        {git
          ? "The fleet host does not trust this git server yet. Verify the fingerprint with the server administrator before accepting. The key is saved on the connected fleet host."
          : `fleet has never connected to ${p.key.host}${p.key.port && p.key.port !== 22 ? `:${p.key.port}` : ""}. Before accepting, compare the fingerprint with the host's own: on the host, run`}
      </p>
      {!git && <pre className="code selectable">ssh-keygen -lf /etc/ssh/ssh_host_*_key.pub</pre>}
      <KeyValue
        rows={[
          ["Remote", <span className="mono" key="u">{p.key.url}</span>],
          ["Key type", first?.keyType],
          ["Fingerprint", <b className="mono" key="f">{first?.fingerprint}</b>],
          ["Adds to", <span className="mono" key="k">{p.key.knownHostsPath}</span>],
        ]}
      />
      {others.length > 0 && <p className="muted">Also offered (not added): {others.map((k) => `${k.keyType} ${k.fingerprint}`).join(", ")}</p>}
      {p.busy && <Loading what="Trusting and connecting…" />}
    </Dialog>
  );
}

function CopyConfirm({ r, more }: { r: CopyRequest; more: number }) {
  const decide = (answer: "once" | "session" | "deny") => void attempt(() => bridge().call("copy.decide", { id: r.id, answer }));
  return (
    <Dialog
      title={`${r.open ? "Open" : "Copy"} request from ${r.fleet}/${r.instance}`}
      icon={r.open ? <TriangleAlert size={18} /> : <Download size={18} />}
      deliberate
      onClose={() => decide("deny")}
      footer={
        <>
          {more > 0 && <span className="muted">{more} more request(s) queued</span>}
          <span className="spacer" />
          <Button onClick={() => decide("deny")}>Deny</Button>
          <Button onClick={() => decide("session")}>Allow {r.open ? "opens" : "copies"} for this session</Button>
          <Button variant="primary" onClick={() => decide("once")}>Allow once</Button>
        </>
      }
    >
      <p className="mono selectable">{r.src} → {r.dstLabel || "your downloads folder"}</p>
      <ul className="effects">
        {(r.effects ?? []).map((e) => (
          <li key={e}>{e}</li>
        ))}
      </ul>
    </Dialog>
  );
}

export interface Dep {
  /** Set for a tool of this machine that the bridge can install (deps.install). */
  id?: string;
  name: string;
  description: string;
  found: boolean;
  /** true shows a "required" chip, false an "optional" one. */
  required?: boolean;
  installUrl: string;
  /** Why a tool that is installed doesn't work yet. */
  problem?: string;
  /** What Install runs here; without it, Install opens installUrl. */
  install?: string;
  /** Claude Code is here to install it (deps.ai). */
  ai?: boolean;
}

const RECHECK_MS = 2000;

/**
 * The first run: what this machine has of what fleet uses, checked again
 * every few seconds. Only "Start Using Fleet" closes it, once the required
 * tools work; until then it comes back with each start of the GUI.
 */
function FirstRun() {
  const [deps, setDeps] = useState<Dep[]>();
  const finished = useInstalls((s) => s.finished);
  const remote = useData((s) => !!s.conn?.remote);
  // Whether a required tool was missing when the dialog opened: fleetd
  // started before it was put there (or before a docker group membership).
  const fixed = useRef<boolean>(undefined);
  const terminal = useInstalls((s) => s.terminal);
  useEffect(() => void setPrefs({ welcomePending: true }), []);
  // Installs that need a terminal run beside this dialog.
  useEffect(() => {
    useInstalls.setState({ side: true });
    return () => {
      if (useInstalls.getState().terminal) terminalEnded(true);
      useInstalls.setState({ side: false });
    };
  }, []);
  useEffect(() => {
    let alive = true;
    let busy = false;
    const check = async () => {
      if (busy) return;
      busy = true;
      try {
        const now = await bridge().call<Dep[]>("deps.check");
        if (!alive) return;
        fixed.current ??= !requirementsMet(now);
        setDeps(now);
      } catch {
        // The next round asks again.
      } finally {
        busy = false;
      }
    };
    void check();
    const timer = setInterval(() => void check(), RECHECK_MS);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, [finished]);
  const ready = requirementsMet(deps);
  const start = () => {
    if (!ready) return;
    setPrefs({ welcomed: true, welcomePending: false });
    if (fixed.current && !remote) void bridge().call("daemon.restart").catch((e: unknown) => notify("error", `Could not restart fleetd: ${errorText(e)}`));
  };
  return (
    <Dialog
      title="Welcome to fleet"
      subtitle="Fleet requires these dependencies"
      size="lg"
      onSubmit={start}
      aside={terminal && <InstallAside t={terminal} />}
      footer={
        <>
          {deps && !ready && <span className="muted">Install the required tools to continue</span>}
          <span className="spacer" />
          <Button variant="ghost" onClick={() => void leave(() => void bridge().call("app.quit"))}>Quit</Button>
          <Button variant="primary" data-autofocus disabled={!ready} onClick={start}>Start Using Fleet</Button>
        </>
      }
    >
      {!deps && <Loading what="Checking…" />}
      {deps?.map((d) => <DepRow key={d.name} d={d} />)}
      <p className="muted">Kubernetes clusters connect in Settings → Kubernetes, and need docker and the devcontainer CLI where fleetd runs.</p>
      <p className="muted">Clipboard support is for the terminal UI; this window doesn't need it.</p>
    </Dialog>
  );
}

/** The terminal where an install goes on, sudo asking for the password. */
function InstallAside({ t }: { t: InstallTerminal }) {
  return (
    <>
      <header className="dialog-head">
        <div className="grow">
          <h2>Install {t.name}</h2>
        </div>
      </header>
      <LocalCommand key={t.n} kind="deps-install" arg={t.id} onDone={() => terminalEnded(false)} onClose={() => terminalEnded(true)} />
    </>
  );
}

/** A tool, whether it's there, and how to install it. */
export function DepRow({ d }: { d: Dep }) {
  const running = useInstalls((s) => s.running);
  const lines = useInstalls((s) => (d.id && s.output?.id === d.id ? s.output.lines : undefined));
  const failed = useInstalls((s) => (d.id ? s.failed[d.id] : undefined));
  const busy = !!d.id && running === d.id;
  const icon = d.found ? (
    <CheckCircle2 size={16} className="tone-text-success" />
  ) : busy ? (
    <Spinner size={16} />
  ) : d.problem ? (
    <TriangleAlert size={16} className="tone-text-warning" />
  ) : (
    <CircleX size={16} className={d.required ? "tone-text-danger" : "faint"} />
  );
  const install = () => {
    if (d.install && d.id) void installTool(d.id, d.name, (id, done) => openLocal("deps-install", `Install ${d.name}`, id, done));
    else void host.openExternal(d.installUrl);
  };
  // Once the terminal beside the dialog has it, the terminal shows its output.
  const beside = useInstalls((s) => !!d.id && s.terminal?.id === d.id);
  const shown = !d.found && !beside && (busy || !!failed) ? lines?.slice(-6) : undefined;
  return (
    <div className="dep">
      {icon}
      <div className="grow">
        <div className="row">
          <b>{d.name}</b>
          {d.required === true && <Badge tone="accent">required</Badge>}
          {d.required === false && <Badge>optional</Badge>}
        </div>
        {d.description && <p className="muted">{d.description}</p>}
        {!d.found && d.problem && <p className="tone-text-warning">{d.problem}</p>}
        {!d.found && failed && <p className="tone-text-danger">{failed}</p>}
        {shown && shown.length > 0 && <pre className="dep-output selectable">{shown.join("\n")}</pre>}
      </div>
      {!d.found && (d.install || d.installUrl || d.id) && (
        <div className="dep-actions">
          {(d.install || d.installUrl) && (
            <Button size="sm" variant="primary" busy={busy} disabled={!!running && !busy} tip={d.install ?? `Opens ${d.installUrl}`} onClick={install}>
              {busy ? "Installing…" : "Install"}
            </Button>
          )}
          {d.id && (
            // The tip is on a span: a disabled button takes no pointer.
            <span className="dep-tip" data-tip={d.ai ? "Opens a terminal where Claude Code installs it with you" : "Claude Code isn't installed"}>
              <Button size="sm" icon={<WandSparkles size={14} />} disabled={!d.ai} onClick={() => void attempt(() => aiInstallTool(d.id!))}>
                AI Install
              </Button>
            </span>
          )}
        </div>
      )}
    </div>
  );
}
