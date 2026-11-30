// The armada: fleet daemons on other machines.
import { Anchor, GripVertical, KeyRound, Plug, Plus, RefreshCw, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { bridge, errorText } from "../api/client";
import { ping, switchTo } from "../actions/armada";
import { useData, type ArmadaEntry } from "../store/data";
import { attempt, notify, openDialog } from "../store/ui";
import { Badge, Button, Callout, cx, Dot, Empty, Field, IconButton, Input, Spinner } from "../ui/basic";
import { dragged, dropOn, endDrag, startDrag } from "../ui/dnd";
import { confirm, Dialog, Loading } from "../ui/overlay";

export function ArmadaPanel() {
  return (
    <div className="page-body is-alone">
      <header className="page-head"><h1>Armada</h1><p className="muted">Fleet daemons on other machines</p></header>
      <ArmadaList />
    </div>
  );
}

const LIST = "armada";

export function ArmadaList() {
  const { entries, loaded, error } = useData((s) => s.armada);
  const [over, setOver] = useState("");
  const sweep = () => void bridge().call("armada.pingAll").catch(() => undefined);
  useEffect(() => {
    void bridge().call("armada.reload").catch(() => undefined);
    sweep();
    const t = setInterval(sweep, 10_000);
    return () => clearInterval(t);
  }, []);
  const registered = entries.filter((e) => e.registered);
  const order = (urls: string[]) => void attempt(() => bridge().call("armada.order", { urls }), "Failed to save remote fleets: ");
  return (
    <>
      {error && <Callout tone="danger">{error}</Callout>}
      <div className="armada-list">
        {entries.map((e) => (
          <div
            key={e.key}
            className={cx("card armada-row", e.current && "is-on", over === e.key && "is-drop")}
            draggable={e.registered}
            onDragStart={(ev) => startDrag(ev, { kind: "order", list: LIST, name: e.url ?? "" }, e.url)}
            onDragEnd={endDrag}
            onDragOver={(ev) => {
              const d = dragged(ev);
              if (d?.kind !== "order" || d.list !== LIST || !e.registered) return;
              ev.preventDefault();
              setOver(e.key);
            }}
            onDragLeave={() => setOver("")}
            onDrop={(ev) => {
              const d = dragged(ev);
              setOver("");
              if (d?.kind !== "order" || d.list !== LIST || d.name === e.url) return;
              ev.preventDefault();
              order(dropOn(registered.map((x) => x.url ?? ""), d.name, e.url ?? ""));
            }}
          >
            <Entry e={e} />
          </div>
        ))}
      </div>
      {!loaded && !error && <Loading what="Loading the armada…" />}
      {loaded && registered.length === 0 && (
        <Empty icon={<Anchor size={20} />} title="No remote fleets">Register the daemon of another machine and switch to it as if it were this one.</Empty>
      )}
      <div className="row">
        <Button variant="soft" icon={<Plus size={14} />} onClick={() => addRemote()}>Add a remote fleet…</Button>
        <Button variant="ghost" icon={<RefreshCw size={14} />} onClick={sweep}>Check all</Button>
      </div>
      <p className="faint">Agent forwarding gives a remote your ssh-agent while you are connected to it, like ssh -A.</p>
    </>
  );
}

function Entry({ e }: { e: ArmadaEntry }) {
  const agent = useData((s) => s.agent);
  const [busy, setBusy] = useState("");
  const call = async (what: string, method: string, p: object) => {
    setBusy(what);
    const r = await attempt(() => bridge().call<{ message: string }>(method, p));
    if (r?.message) notify("success", r.message);
    setBusy("");
  };
  const remove = async () => {
    if (await confirm({ title: "Remove remote fleet", body: `Forget ${e.name}? Nothing on it changes${e.current ? ", and the GUI stays connected to it" : ""}.`, confirm: "Remove", danger: true })) void call("removing…", "armada.remove", { url: e.url });
  };
  const up = useData((d) => d.conn?.state === "connected");
  const s = e.current && up && !e.status.state ? { state: "connected" as const, detail: "" } : e.status;
  const word = s.state === "error" ? s.detail : s.state === "pinging" ? "pinging…" : s.state === "connected" ? "online" : "";
  return (
    <div className="row">
      {e.registered ? <GripVertical size={14} className="faint grip" /> : <Anchor size={14} className="faint" />}
      <Dot tone={s.state === "connected" ? "success" : s.state === "error" ? "danger" : "neutral"} pulse={s.state === "pinging"} />
      <div className="grow">
        <div className="row">
          <b className="truncate">{e.name}</b>
          {e.badge && <Badge>{e.badge.replace(/[[\]]/g, "")}</Badge>}
          {e.current && <Badge tone="accent">current</Badge>}
        </div>
        <p className="muted truncate selectable">
          {e.url}
          {e.url && word && " · "}
          <span className={cx(s.state === "error" && "tone-text-danger")}>{word}</span>
        </p>
        {e.current && e.forwardAgent && <p className="faint">{agentText(agent)}</p>}
        {busy && <p className="faint">{busy}</p>}
      </div>
      {e.registered && (
        <Button size="sm" variant={e.forwardAgent ? "soft" : "ghost"} icon={<KeyRound size={13} />} disabled={!!busy} onClick={() => void call("saving…", "armada.agent", { url: e.url, on: !e.forwardAgent })}>
          agent {e.forwardAgent ? "on" : "off"}
        </Button>
      )}
      {e.url && <IconButton size="sm" tip="Ping now" icon={s.state === "pinging" ? <Spinner size={13} /> : <RefreshCw size={13} />} onClick={() => void ping(e)} />}
      {e.registered && <IconButton size="sm" variant="danger" tip="Remove" icon={<Trash2 size={13} />} disabled={!!busy} onClick={() => void remove()} />}
      <Button size="sm" variant={e.current ? "ghost" : "primary"} icon={<Plug size={13} />} disabled={e.current && s.state !== "error"} onClick={() => void switchTo(e)}>{e.current ? (s.state === "error" ? "Retry" : "Connected") : "Switch"}</Button>
    </div>
  );
}

function agentText(a: { state: string; uses?: number; detail?: string } | undefined): string {
  const uses = a?.uses ? (a.uses === 1 ? "used once" : `used ${a.uses} times`) : "no uses yet";
  switch (a?.state) {
    case "active":
      return `forwarding your ssh-agent: ${uses}`;
    case "standby":
      return `standing by — a newer client is attached${a.uses ? `, ${uses}` : ""}`;
    case "noAgent":
      return `no local agent ${a.detail ?? ""}`;
    case "refused":
      return `refused ${a.detail ?? ""}`;
    case "unsupported":
      return "unsupported: the remote fleet is too old — update it";
  }
  return "ssh-agent: connecting…";
}

export function addRemote(): void {
  openDialog((close) => <AddDialog onClose={close} />);
}

function AddDialog({ onClose }: { onClose: () => void }) {
  const [url, setUrl] = useState("");
  const [token, setToken] = useState("");
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const entries = useData((s) => s.armada.entries);
  const ssh = url.trim().startsWith("ssh://");
  const add = async () => {
    const u = url.trim();
    if (!u) return setProblem("Enter the remote fleet's gateway URL");
    if (entries.some((e) => e.registered && e.url === u)) return setProblem("That remote fleet is already registered");
    if (ssh && !sshLooksValid(u)) return setProblem("Enter an ssh://[user@]host[:port] URL");
    if (!ssh && !token.trim()) return setProblem("Enter the remote fleet's bearer token");
    setBusy(true);
    setProblem("");
    try {
      const { message } = await bridge().call<{ message: string }>("armada.add", { url: u, token: ssh ? "" : token.trim() });
      if (message) notify("success", message);
      onClose();
    } catch (e) {
      setProblem(errorText(e));
    }
    setBusy(false);
  };
  return (
    <Dialog
      title="Add a remote fleet"
      subtitle="Reach it through its gateway, or over SSH"
      onClose={() => !busy && onClose()}
      onSubmit={() => void add()}
      footer={
        <>
          <Button variant="ghost" disabled={busy} onClick={onClose}>Cancel</Button>
          <Button variant="primary" busy={busy} onClick={() => void add()}>{busy ? "Testing connection…" : "Add"}</Button>
        </>
      }
    >
      <Field label="URL" error={problem && (ssh || !problem.includes("token")) ? problem : undefined} hint="Remote access has to be enabled in its settings">
        <Input data-autofocus placeholder="https://gateway.example.com/<session-id>  or  ssh://user@host" maxLength={512} value={url} readOnly={busy} onValue={(v) => (setUrl(v), setProblem(""))} />
      </Field>
      {!ssh && (
        <Field label="Bearer token" error={problem.includes("token") ? problem : undefined} hint="~/.fleet/mcp.token on the remote">
          <Input type="password" maxLength={512} value={token} readOnly={busy} onValue={(v) => (setToken(v), setProblem(""))} />
        </Field>
      )}
    </Dialog>
  );
}

function sshLooksValid(u: string): boolean {
  return /^ssh:\/\/([^@/?#\s]+@)?(\[[0-9a-fA-F:]+\]|[^:/?#@\s]+)(:\d+)?\/?$/.test(u);
}
