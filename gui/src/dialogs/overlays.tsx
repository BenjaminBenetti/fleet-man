import { CheckCircle2, CircleX, Download, KeyRound, Sparkles, TriangleAlert } from "lucide-react";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { bridge, errorText } from "../api/client";
import { host } from "../api/host";
import { leave } from "../dock/dock";
import { useData, type CopyRequest, type HostKeyPrompt } from "../store/data";
import { attempt, notify, setPrefs, usePref, useUI } from "../store/ui";
import { Badge, Button, KeyValue } from "../ui/basic";
import { Dialog, Loading } from "../ui/overlay";
import { Markdown } from "../ui/Markdown";

/** What the daemon or an instance asks; one at a time, over everything. */
export function Overlays() {
  const notes = useData((s) => s.releaseNotes);
  const key = useData((s) => s.hostKey);
  const copies = useData((s) => s.copyRequests);
  const app = useData((s) => s.app);
  const welcomed = usePref("welcomed");
  const doc = useUI((s) => s.activeDoc);
  let body;
  if (app?.firstRun && !welcomed) body = <FirstRun onDone={() => setPrefs({ welcomed: true })} />;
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
  name: string;
  description: string;
  found: boolean;
  required: boolean;
  installUrl: string;
}

/** The first run: what this machine has of what fleet uses. */
function FirstRun({ onDone }: { onDone: () => void }) {
  const [deps, setDeps] = useState<Dep[]>();
  useEffect(() => void attempt(async () => setDeps(await bridge().call("deps.check"))), []);
  return (
    <Dialog
      title="Welcome to fleet"
      subtitle="What this machine has of what fleet uses"
      size="lg"
      onClose={onDone}
      onSubmit={onDone}
      footer={
        <>
          <Button variant="ghost" onClick={() => void leave(() => void bridge().call("app.quit"))}>Quit</Button>
          <Button variant="primary" data-autofocus onClick={onDone}>Continue</Button>
        </>
      }
    >
      {!deps && <Loading what="Checking…" />}
      {deps?.map((d) => <DepRow key={d.name} d={d} />)}
      <p className="muted">Kubernetes clusters connect in Settings → Kubernetes, and need docker and the devcontainer CLI where fleetd runs.</p>
      <p className="muted">tmux and the clipboard tools serve the terminal UI; this window needs neither.</p>
    </Dialog>
  );
}

export function DepRow({ d }: { d: Dep }) {
  return (
    <div className="dep">
      {d.found ? <CheckCircle2 size={16} className="tone-text-success" /> : <CircleX size={16} className={d.required ? "tone-text-danger" : "faint"} />}
      <div className="grow">
        <div className="row">
          <b>{d.name}</b>
          {!d.required && <Badge>optional</Badge>}
        </div>
        <p className="muted">{d.description}</p>
      </div>
      {!d.found && d.installUrl && <Button size="sm" onClick={() => void host.openExternal(d.installUrl)}>Install</Button>}
    </div>
  );
}

