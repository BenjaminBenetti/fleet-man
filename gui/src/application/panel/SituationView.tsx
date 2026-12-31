// What fills the panel when there is no map to show.
import { Boxes, CloudOff, Container, Copy, FileCode2, Lock, Play, Power, RefreshCw, TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";
import { Button, copyText, IconButton, notify, Spinner } from "../shared/kit";
import { short } from "../shared/words";
import type { ComposeFile } from "../model";
import type { Situation } from "./situation";
import { clusterTitle } from "./notices";

export interface SituationActions {
  startInstance?(): void;
  startCluster?(name: string): void;
  /** Runs `docker compose up -d` for the file. */
  startFile?(path: string): void;
  openFile?(path: string): void;
  /** Looks again, or tries again. */
  again?(): void;
  showLogs?(): void;
}

function Notice({ icon, title, children, extra, actions, busy }: { icon: ReactNode; title: string; children?: ReactNode; extra?: ReactNode; actions?: ReactNode; busy?: boolean }) {
  return (
    <div className="av-state empty" role="status">
      <div className="empty-icon">{busy ? <Spinner size={20} /> : icon}</div>
      <h3>{title}</h3>
      {children && <p>{children}</p>}
      {extra}
      {actions && <div className="row center wrap">{actions}</div>}
    </div>
  );
}

function Command({ text }: { text: string }) {
  return <span className="av-command"><code className="selectable">{text}</code><IconButton size="sm" tip="Copy the command" icon={<Copy size={12} />} onClick={() => void copyText(text).then(() => notify("success", "Command copied to clipboard"), () => notify("error", "Could not copy the command"))} /></span>;
}

/** There is no map to show: what is the case, and what to do. */
export function SituationView({ of: s, actions: a = {}, busy }: { of: Situation; actions?: SituationActions; busy?: boolean }) {
  const again = (label = "Check again") => a.again && <Button icon={<RefreshCw size={14} />} busy={busy} onClick={a.again}>{label}</Button>;
  switch (s.state) {
    case "no-instance":
      return <Notice icon={<Boxes size={20} />} title="No instance chosen">Choose an instance above to see the application that runs in it.</Notice>;
    case "instance-stopped":
      return <Notice icon={<Power size={20} />} title={`${s.instance} is stopped`} actions={a.startInstance && <Button variant="primary" icon={<Play size={14} />} busy={busy} onClick={a.startInstance}>Start</Button>}>Start the instance to see its application.</Notice>;
    case "instance-starting":
      return <Notice busy icon={undefined} title={`${s.instance} is ${s.rebuilding ? "being rebuilt" : "starting"}`} actions={a.showLogs && <Button onClick={a.showLogs}>Show the log</Button>}>{s.step ? `Now ${s.step}. ` : ""}The map appears as soon as the instance runs.</Notice>;
    case "instance-unavailable":
      return <Notice icon={<Power size={20} />} title={s.word === "failed" ? `${s.instance} failed` : `${s.instance} is ${s.word}`} actions={a.showLogs && <Button onClick={a.showLogs}>Show the log</Button>} extra={s.error && <pre className="av-output selectable">{s.error}</pre>}>The map appears when the instance runs.</Notice>;
    case "unsupported":
      return <Notice icon={<Boxes size={20} />} title="This daemon does not support Application" actions={again()}>Update the Fleet daemon to see what runs in this instance.</Notice>;
    case "disconnected":
      return <Notice icon={<CloudOff size={20} />} title="The connection to Fleet is lost" actions={again("Try now")}>Fleet keeps trying to reconnect.</Notice>;
    case "no-engine":
      if (s.detail) return <Notice icon={<Container size={20} />} title="Container access unavailable" actions={again()}>{s.detail}</Notice>;
      return <Notice icon={<Container size={20} />} title="No applications found" actions={again()}>Start an app that listens on a TCP port in {s.instance}, or check that Docker, Podman or kubectl works there.</Notice>;
    case "nothing-running": {
      const { docker, cluster } = s.ready ?? { docker: true }, ready = [docker && "The container engine is available.", cluster && `The cluster ${cluster} answers.`].filter(Boolean).join(" "), one = s.files.length === 1;
      if (s.files.length) return <Notice icon={<Container size={20} />} title="No applications found" actions={again()} extra={<Files files={s.files} actions={a} busy={busy} />}>{ready} {s.before ? `What ran here came from ${one ? "this Compose file" : "these Compose files"}. Start it again, or wait for something else to start.` : `${one ? "This Compose file was" : "These Compose files were"} found in the workspace.`}</Notice>;
      return <Notice icon={<Container size={20} />} title="No applications found" actions={again()}>{ready} Start a service in this instance to see it here.</Notice>;
    }
    case "denied":
      if (!s.socket) return <Notice icon={<Lock size={20} />} title="Container access denied" actions={again()}>{s.detail || "Check the container engine’s access policy for this user."}</Notice>;
      return <Notice icon={<Lock size={20} />} title="Container access denied" actions={again()} extra={<Command text="id" />}>{s.user} cannot open {s.socket}. Check the user’s groups and the permissions on the socket.</Notice>;
    case "cluster-starting":
      return <Notice busy icon={null} title={`Starting ${s.cluster}`}>{s.progress}</Notice>;
    case "cluster-off": {
      const start = s.canStart && a.startCluster && (
        <Button variant="primary" icon={<Play size={14} />} disabled={busy} onClick={() => a.startCluster!(s.cluster)}>
          Start {s.cluster}
        </Button>
      );
      const detail = s.detail && s.detail !== "Cluster stopped" ? s.detail : undefined;
      const advice = start ? "Starting it can take a minute and a few GB of memory."
        : s.detail === "Cluster stopped" ? "Start it, or choose another context."
        : "Check the context and your access with kubectl in this instance.";
      return (
        <Notice icon={<CloudOff size={20} />} title={clusterTitle(s.cluster, s.detail, s.canStart)} actions={<>{start}{again()}</>}>
          {detail || advice}
        </Notice>
      );
    }
    case "helper-starting":
      return <Notice busy icon={undefined} title="Getting ready">{s.step || "Fleet is starting a helper to see what runs in this instance."}</Notice>;
    case "helper-failed":
      return <Notice icon={<TriangleAlert size={20} />} title="The helper did not start" actions={<>{again("Try again")}{a.showLogs && <Button variant="ghost" onClick={a.showLogs}>Show the log</Button>}</>} extra={<pre className="av-output selectable">{s.error}</pre>}>Without it Fleet cannot see what runs in the instance. Your application is not affected.</Notice>;
  }
}

function Files({ files, actions, busy }: { files: ComposeFile[]; actions: SituationActions; busy?: boolean }) {
  return (
    <ul className="av-files">
      {files.map((f) => (
        <li key={f.path}>
          <FileCode2 size={15} aria-hidden />
          <span className="grow">
            {f.canOpen && actions.openFile ? <button type="button" className="link mono truncate" onClick={() => actions.openFile!(f.path)}>{f.path}</button> : <span className="mono truncate">{f.path}</span>}
            <span className="muted truncate" data-tip={f.services.join("\n")}>{short(f.services, 3)}</span>
          </span>
          {f.canStart && actions.startFile && <Button size="sm" icon={<Play size={12} />} tip={`docker compose -f ${f.path} up -d`} disabled={busy} onClick={() => actions.startFile!(f.path)}>Start</Button>}
        </li>
      ))}
    </ul>
  );
}
