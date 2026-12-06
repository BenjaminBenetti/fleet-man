// VS Code (code-server) in an instance, in a panel: the bridge readies it and
// serves it on this machine's loopback, and the panel frames that page.
import type { IDockviewPanelProps } from "dockview-react";
import { Code2, RotateCw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { bridge, errorText } from "../api/client";
import { host } from "../api/host";
import { startInstance } from "../actions/instances";
import type { PanelParams } from "../dock/dock";
import { editorOrigin, stepShare, type EditorStep } from "../lib/editor";
import { bytes, displayName, isBusy, isRunning } from "../lib/instance";
import { useData, useInstance } from "../store/data";
import { Button, Spinner } from "../ui/basic";

/** `ups` is how many times the GUI had got on the daemon when it failed. */
type Phase = { kind: "opening"; step?: EditorStep } | { kind: "ready"; url: string } | { kind: "failed"; error: string; ups: number };

export function EditorPanel({ params, api }: IDockviewPanelProps<PanelParams["editor"]>) {
  const { fleet, instance } = params;
  const inst = useInstance({ fleet, instance });
  const running = isRunning(inst);
  const [phase, setPhase] = useState<Phase>({ kind: "opening" });
  const [attempt, setAttempt] = useState(0);
  const frame = useRef<HTMLIFrameElement>(null);
  const up = useData((s) => s.conn?.state === "connected");
  // The times the GUI got on the daemon, and back on it after losing it.
  const ups = useRef(0);
  const [upsSeen, setUpsSeen] = useState(0);
  useEffect(() => {
    if (up) setUpsSeen(++ups.current);
  }, [up]);

  useEffect(() => {
    if (!running) return;
    setPhase({ kind: "opening" });
    let url = "";
    const s = bridge().stream<{ step?: EditorStep; url?: string }>("codeServer.open", { fleet, instance }, {
      event: (e) => {
        if (e.step) setPhase({ kind: "opening", step: e.step });
        if (e.url) url = e.url;
      },
    });
    s.done.then(
      () => {
        const origin = editorOrigin(url);
        if (!origin) return setPhase({ kind: "failed", error: "The bridge gave no page to show", ups: ups.current });
        void host?.allowFrame?.(origin);
        setPhase({ kind: "ready", url });
      },
      (e: unknown) => setPhase({ kind: "failed", error: errorText(e), ups: ups.current }),
    );
    return () => s.cancel();
  }, [fleet, instance, running, attempt]);

  // What failed for want of the daemon (it restarted, the link to it dropped)
  // goes again once the GUI is back on it.
  useEffect(() => {
    if (phase.kind === "failed" && upsSeen > phase.ups) setAttempt((a) => a + 1);
  }, [upsSeen, phase]);

  // The keys go to VS Code once its panel is the active one.
  useEffect(() => {
    const sub = api.onDidActiveChange((e) => e.isActive && setTimeout(() => api.isActive && frame.current?.focus(), 0));
    return () => sub.dispose();
  }, [api]);

  const name = inst ? displayName(inst) : instance;
  if (!running) {
    const busy = isBusy(inst);
    return (
      <Shown title={inst ? `${name} is not running` : `${name} is gone`} actions={
        <>
          <Button onClick={() => api.close()}>Close</Button>
          {inst && <Button variant="primary" busy={busy} disabled={busy} onClick={() => void startInstance({ fleet, instance })}>Start</Button>}
        </>
      }>
        VS Code opens here once it runs.
      </Shown>
    );
  }
  if (phase.kind === "failed") {
    return (
      <Shown title="VS Code did not open" actions={
        <>
          <Button onClick={() => api.close()}>Close</Button>
          <Button variant="primary" icon={<RotateCw size={14} />} onClick={() => setAttempt(attempt + 1)}>Try again</Button>
        </>
      }>
        <span className="selectable">{phase.error}</span>
      </Shown>
    );
  }
  if (phase.kind === "opening") {
    const share = stepShare(phase.step);
    return (
      <Shown title={`Opening VS Code in ${name}`} busy actions={<Button onClick={() => api.close()}>Cancel</Button>}>
        <span>{phase.step?.text ?? "Starting VS Code"}…</span>
        {share !== undefined && (
          <>
            <span className="editor-bar"><span style={{ width: `${Math.round(share * 100)}%` }} /></span>
            <span className="faint">{bytes(phase.step!.done)} of {bytes(phase.step!.total)}</span>
          </>
        )}
      </Shown>
    );
  }
  return (
    <div className="editor-frame">
      <iframe
        ref={frame}
        src={phase.url}
        title={`VS Code in ${name}`}
        allow="clipboard-read; clipboard-write; fullscreen"
        onLoad={() => api.isActive && frame.current?.focus()}
      />
    </div>
  );
}

/** What the panel shows in place of VS Code. */
function Shown({ title, busy, actions, children }: { title: string; busy?: boolean; actions: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="empty editor-shown">
      <div className="empty-icon">{busy ? <Spinner size={20} /> : <Code2 size={20} />}</div>
      <h3>{title}</h3>
      <div className="editor-note">{children}</div>
      <div className="row center">{actions}</div>
    </div>
  );
}
