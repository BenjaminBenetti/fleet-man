import { ArrowRight, Trash2 } from "lucide-react";
import { useState } from "react";
import { bridge, errorText } from "../api/client";
import { refKey, type Ref } from "../lib/instance";
import { data, useData, type ForwardView } from "../store/data";
import { attempt, notify } from "../store/ui";
import { Badge, Button, Field, IconButton, Input, Toggle } from "../ui/basic";
import { Dialog } from "../ui/overlay";

/** "8080:80" as its two ports, with the TUI's messages. */
export function parsePorts(text: string): { local: number; remote: number } {
  const parts = text.split(":");
  // One port is the same on both sides.
  if (parts.length === 1) parts.push(parts[0]!);
  if (parts.length !== 2) throw new Error("expected local:remote (e.g. 8080:80)");
  const port = (s: string, what: string) => {
    const n = /^\d+$/.test(s.trim()) ? Number(s) : 0;
    if (n < 1 || n > 65535) throw new Error(`invalid ${what} port "${s}"`);
    return n;
  };
  return { local: port(parts[0]!, "local"), remote: port(parts[1]!, "remote") };
}

export async function addForward(r: Ref, text: string, halfClose: boolean): Promise<void> {
  const { local, remote } = parsePorts(text);
  await bridge().call("forward.add", { fleet: r.fleet, instance: r.instance, local, remote, halfClose });
  notify("success", `Forwarding localhost:${local} -> ${r.instance}:${remote}${halfClose ? " (half-close)" : ""}`);
}

export function removeForward(r: Ref, f: ForwardView): Promise<unknown> {
  return attempt(async () => {
    await bridge().call("forward.remove", { fleet: r.fleet, instance: r.instance, local: f.local });
    notify("success", `Removed forward ${f.label}`);
  });
}

const NONE: ForwardView[] = [];

export function ForwardList({ r, forwards }: { r: Ref; forwards: ForwardView[] }) {
  return (
    <div className="list">
      {forwards.map((f) => (
        <div key={f.local} className="list-row">
          <button type="button" className="link mono" data-tip="Open in the browser" onClick={() => void attempt(() => bridge().call("url.open", { url: `http://localhost:${f.local}` }))}>
            localhost:{f.local}
          </button>
          <ArrowRight size={13} className="faint" />
          <span className="mono">{f.browserProxy ? "browser proxy" : f.remote}</span>
          {f.halfClose && <Badge>half-close</Badge>}
          <span className="spacer" />
          <IconButton size="sm" variant="danger" tip={f.browserProxy ? "End the browser's proxy" : "Remove the forward"} icon={<Trash2 size={13} />} onClick={() => void removeForward(r, f)} />
        </div>
      ))}
    </div>
  );
}

export function ForwardForm({ r, autoFocus }: { r: Ref; autoFocus?: boolean }) {
  const [text, setText] = useState("");
  const [half, setHalf] = useState(false);
  const [problem, setProblem] = useState("");
  const add = async () => {
    if (!text.trim()) return;
    try {
      await addForward(r, text.trim(), half);
      setText("");
    } catch (e) {
      setProblem(errorText(e));
    }
  };
  return (
    <>
      <Field error={problem}>
        <div className="row">
          <Input
            data-autofocus={autoFocus ? "" : undefined}
            className="mono"
            placeholder="local:remote (e.g. 8080:80)"
            maxLength={11}
            value={text}
            onValue={(v) => (setText(v), setProblem(""))}
            onKeyDown={(e) => {
              if (e.key !== "Enter") return;
              e.preventDefault();
              e.stopPropagation();
              void add();
            }}
          />
          <Button variant="primary" onClick={() => void add()}>Forward</Button>
        </div>
      </Field>
      <Field inline label="Half-close" hint={half ? "On (Kubernetes: via the pod agent)" : "Off"}>
        <Toggle checked={half} onChange={setHalf} />
      </Field>
    </>
  );
}

export function PortForwardDialog({ r, onClose }: { r: Ref; onClose: () => void }) {
  const forwards = useData((s) => s.forwards[refKey(r)]) ?? NONE;
  const close = () => {
    const n = data().forwards[refKey(r)]?.length ?? 0;
    if (n) notify("info", `${n} port forward(s) active on ${refKey(r)}`);
    onClose();
  };
  return (
    <Dialog title="Port forwards" subtitle={refKey(r)} size="sm" onClose={close} footer={<Button variant="primary" onClick={close}>Done</Button>}>
      {forwards.length ? <ForwardList r={r} forwards={forwards} /> : <p className="muted">No active forwards</p>}
      <ForwardForm r={r} autoFocus />
    </Dialog>
  );
}
