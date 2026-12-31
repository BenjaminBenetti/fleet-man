// Panels around the main ones: the inspector, the dashboard, activity, ports,
// logs and local commands.
import type { IDockviewPanelProps } from "dockview-react";
import { Activity, AppWindow, Boxes, CheckCheck, Code2, Copy, FileText, FolderOpen, GitBranch, GitPullRequest, Globe, Hammer, History, ListX, Monitor, Network, Play, Plus, RotateCw, Server, Square, SquareTerminal, Tag, Trash2 } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { shellCommand } from "../application/shell";
import { bridge, errorText, rpcStream, type Stream } from "../api/client";
import { copyText, host } from "../api/host";
import { cloneInstance, deleteInstance, newInstance, newSession, openBrowser, openEditor, openInstance, openPr, plainShell, portForward, rebuildInstance, shipPr, showLogs, tagInstance, toggleInstance } from "../actions/instances";
import { openSessionGroup } from "../actions/sessions";
import { desktopMenu, fleetMenu, instanceMenu, sessionMenu } from "../actions/menus";
import { openDesktop } from "../actions/desktops";
import { desktopLabel } from "../lib/desktops";
import { newFleet } from "../dialogs/newFleet";
import { BackendIcon } from "../dialogs/instance";
import { ForwardForm, ForwardList } from "../dialogs/ports";
import { leave, opened, storeDock, type ActivityTab, type PanelParams } from "../dock/dock";
import { localDone, openApplication, openAutomation, openFiles, openFleet, openRuns } from "../dock/open";
import { activity, ago, branchOf, colorVar, cpu, displayName, duration, isBusy, isRunning, memory, parseRef, prBadges, refKey, shipTool, shortId, STATUS, statsOf, stepLabel, targetLabel, toolName, type Ref } from "../lib/instance";
import { following, resuming, sessionOf, startOver } from "../lib/agentTab";
import { kubeNotes } from "../lib/kube";
import { groupLabel, sessionGroups } from "../lib/sessions";
import { data, savedLayouts, useData, useFleets, useInstance, useLayouts, useRuntime } from "../store/data";
import { clearJobs, useJobs, type Job } from "../store/jobs";
import { markAllRead, useUnread } from "../store/notifications";
import { notify, select, selectedRef, useActiveKey, useUI } from "../store/ui";
import { FleetTerminal, type TermState } from "../term/terminal";
import { Badge, Button, Callout, Card, cx, Dot, Empty, IconButton, KeyValue, Segmented, Select, Spinner, Toggle } from "../ui/basic";
import { Loading, openMenu, type MenuItem } from "../ui/overlay";
import { PaneOverlay, TermHost } from "./group";
import { ActivityDot } from "./explorer";
import { PrBadges, ReviewIcon } from "./pr";
import { AllRuns, useVisible } from "./runs";

// ---- inspector -------------------------------------------------------------------

export function InspectorPanel() {
  const sel = useUI((s) => s.selection);
  const r = selectedRef(sel);
  const fleets = useFleets();
  if (r) return <InstanceInspector key={refKey(r)} r={r} />;
  const fleet = sel ? fleets.find((f) => f.name === sel.fleet) : undefined;
  if (!fleet) return <Empty icon={<Server size={22} />} title="Nothing selected">Pick a fleet or an instance in the explorer.</Empty>;
  const running = fleet.instances.filter(isRunning).length;
  const s = fleet.settings;
  return (
    <div className="inspector">
      <div className="inspector-head">
        <div className="grow">
          <h2 className="truncate">{fleet.name}</h2>
          <p className="muted truncate selectable">{fleet.remote}</p>
        </div>
      </div>
      <div className="row wrap">
        <Button size="sm" variant="soft" icon={<Plus size={13} />} onClick={() => void newInstance(fleet.name)}>New instance</Button>
        <Button size="sm" onClick={() => openFleet(fleet.name)}>Settings</Button>
        <Button size="sm" onClick={() => openAutomation(fleet.name)}>Automation</Button>
        <IconButton tip="More" icon={<span>⋯</span>} onClick={(e) => openMenu(e.currentTarget, fleetMenu(fleet))} />
      </div>
      <Card title="Details">
        <KeyValue
          rows={[
            ["Instances", `${fleet.instances.length} (${running} running)`],
            ["Agents", [s?.claudeCodeMount && "Claude", s?.codexMount && "Codex", s?.auggieMount && "Auggie"].filter(Boolean).join(", ") || "none"],
            ["Fleet MCP", s?.fleetMcp ? "on" : "off"],
            ["Caching", [s?.buildkitServer && "Buildkit", s?.debCacheServer && "Deb", s?.imageCacheServer && "Images"].filter(Boolean).join(", ") || "off"],
            ["Layouts", s?.layoutPresets.length ?? 0],
            ["Triggers", s?.triggers.length ?? 0],
            ["Workflows", s?.workflows.length ?? 0],
          ]}
        />
      </Card>
      <Card title="Instances">
        <div className="list">
          {fleet.instances.map((i) => (
            <div key={i.name} className="list-row is-clickable" onClick={() => select({ kind: "instance", fleet: fleet.name, instance: i.name })}>
              <Dot tone={STATUS[i.status].tone} pulse={isBusy(i)} />
              <span className="truncate" style={{ color: colorVar(i.color) }}>{displayName(i)}</span>
              <span className="spacer" />
              <span className="faint">{STATUS[i.status].word}</span>
            </div>
          ))}
          {fleet.instances.length === 0 && <p className="muted">None yet</p>}
        </div>
      </Card>
    </div>
  );
}

function InstanceInspector({ r }: { r: Ref }) {
  const i = useInstance(r);
  const rt = useRuntime(r);
  const layouts = useLayouts(r);
  const clusters = useData((s) => s.clusters);
  const forwards = useData((s) => s.forwards[refKey(r)]);
  const job = useData((s) => s.jobs[refKey(r)]);
  const remote = useData((s) => !!s.conn?.remote);
  const fleet = useData((s) => s.state?.fleets[r.fleet]);
  const groups = useMemo(() => (i ? sessionGroups(i.name, rt, layouts) : []), [i, rt, layouts]);
  if (!i) return <Empty title={`${refKey(r)} is gone`} />;
  const st = STATUS[i.status];
  const { notes, unknown } = kubeNotes(i, rt, clusters?.find((c) => c.cluster?.id === i.kubeCluster), remote);
  const act = activity(i, rt, unknown);
  const stats = statsOf(i, rt, unknown);
  const pr = rt?.prStatus;
  const prs = prBadges({ ...i, tag: "" }, pr);
  const running = isRunning(i);
  const branch = branchOf(i, rt);
  return (
    <div className="inspector">
      <div className="inspector-head">
        <span className="avatar" style={{ "--c": colorVar(i.color) ?? "var(--accent-text)" } as React.CSSProperties}>{displayName(i).slice(0, 2).toUpperCase()}</span>
        <div className="grow">
          <h2 className="truncate">{displayName(i)}</h2>
          <p className="muted truncate">{refKey(r)}</p>
        </div>
        <Badge tone={st.tone}>{isBusy(i) && <Spinner size={11} />} {st.word}</Badge>
      </div>
      {job && isBusy(i) && <p className="muted">{stepLabel(job.currentStep)}…</p>}
      {i.error && <Callout tone="danger">{i.error}</Callout>}
      {i.warnings.map((w) => <Callout key={w} tone="warning">{w}</Callout>)}
      {notes.map((n) => <Callout key={n} tone="warning">{n}</Callout>)}
      <div className="action-grid">
        <Action icon={<SquareTerminal size={15} />} label="Shell" run={() => openInstance(r)} />
        <Action icon={running ? <Square size={15} /> : <Play size={15} />} label={running ? "Stop" : "Start"} disabled={isBusy(i)} run={() => toggleInstance(r)} />
        <Action icon={<Code2 size={15} />} label="VS Code" disabled={!running} run={() => void openEditor(r)} />
        <Action icon={<Globe size={15} />} label="Browser" disabled={!running} run={() => void openBrowser(r)} />
        <Action icon={<Boxes size={15} />} label="Application" run={() => openApplication()} />
        <Action icon={<FolderOpen size={15} />} label="Files" disabled={!running} run={() => openFiles()} />
        <Action icon={<FileText size={15} />} label="Logs" run={() => showLogs(r)} />
        <Action icon={<Network size={15} />} label="Ports" disabled={!running} run={() => portForward(r)} />
        <Action icon={<Copy size={15} />} label="Clone" disabled={!i.containerId} run={() => cloneInstance(r)} />
        <Action icon={<Hammer size={15} />} label="Rebuild" disabled={isBusy(i)} run={() => void rebuildInstance(r)} />
      </div>
      <Card title="Details" actions={<IconButton size="sm" tip="More" icon={<span>⋯</span>} onClick={(e) => openMenu(e.currentTarget, instanceMenu(r))} />}>
        <KeyValue
          rows={[
            running && ["Agent", act === "question" ? "Waiting for user" : act === "working" ? `${toolName(rt?.agentTool)} is working` : act === "waiting" ? `${toolName(rt?.agentTool)} is waiting` : act],
            ["Branch", branch || "default"],
            ["Tag", i.tag ? <button key="t" type="button" className="link" onClick={() => tagInstance(r)}>{i.tag}</button> : <button key="t" type="button" className="link faint" onClick={() => tagInstance(r)}>add…</button>],
            ["Deployed to", <span className="row end" key="b"><BackendIcon backend={i.backend} size={13} /> {targetLabel({ backend: i.backend, kubeCluster: i.kubeCluster ?? "" }, clusters)}</span>],
            !!i.containerId && ["Container", <span className="mono" key="c">{shortId(i.containerId)}</span>],
            !!i.createdAt && ["Created", ago(i.createdAt)],
            !!stats && ["CPU", cpu(stats.cpuMillicores)],
            !!stats && ["Memory", memory(stats.memoryMb)],
            !!i.workspaceDir && ["Workspace", <span className="mono" key="w" data-tip={i.workspaceDir}>{i.workspaceDir}</span>],
            i.automated && ["Made by", i.workflowRun ? <button key="m" type="button" className="link" onClick={() => openRuns(r.fleet, "", i.workflowRun)}>workflow run</button> : "automation"],
          ]}
        />
      </Card>
      {running && (
        <Card title="Sessions" icon={<SquareTerminal size={14} />} actions={<IconButton size="sm" tip="New session" icon={<Plus size={14} />} onClick={() => newSession(r)} />}>
          <div className="list">
            {groups.map((g) => (
              <div key={`${g.grouped}${g.id}`} className={cx("list-row is-clickable", g.dead && "is-dead")} onClick={() => openSessionGroup(r, g)} onContextMenu={(e) => openMenu(e, sessionMenu(r, g))}>
                <Dot tone={g.dead ? "neutral" : "success"} />
                <span className="truncate">{groupLabel(g)}</span>
                {g.shipUrl && <span aria-hidden>🚢</span>}
                <span className="spacer" />
                {g.attached && <span className="faint">attached</span>}
              </div>
            ))}
            {rt?.desktops?.map((d) => (
              <div key={d.id} className="list-row is-clickable" onClick={() => openDesktop(r, d)} onContextMenu={(e) => openMenu(e, desktopMenu(r, d))}>
                <Monitor size={13} />
                <span className="truncate">{d.name}</span>
                <span className="spacer" />
                <span className="faint truncate">{desktopLabel(d)}</span>
              </div>
            ))}
            {groups.length === 0 && !rt?.desktops?.length && <p className="muted">None yet</p>}
          </div>
          <div className="row"><Button size="sm" variant="ghost" onClick={() => plainShell(r)}>Plain shell</Button></div>
        </Card>
      )}
      {prs.length > 0 && pr && (
        <Card title={pr.prs.length > 1 ? "Pull requests" : "Pull request"} icon={<GitPullRequest size={14} />} actions={pr.openCount > 0 && fleet && shipTool(fleet) ? <Button size="sm" variant="soft" onClick={() => void shipPr(r)}>Ship</Button> : undefined}>
          {/* A daemon that tells only their sum: the sum, then the PRs. */}
          {!prs[0]!.ref && pr.prs.length > 1 && (
            <div className="row wrap">
              <PrBadges r={r} badges={prs} prs={pr.prs} checks />
            </div>
          )}
          <div className="list">
            {pr.prs.map((p) => {
              const b = prs.find((x) => x.ref?.url === p.url);
              return (
                <div key={p.url} className="list-row is-clickable pr-list-row" onClick={() => void openPr(r, p)}>
                  {b && <Badge tone={b.tone}><GitPullRequest size={11} /> #{p.number}</Badge>}
                  {!b && <span className="faint">#{p.number}</span>}
                  <span className="truncate grow">{p.title}</span>
                  {b?.review && <span className="pr-review-word" data-tip={b.review.word}><ReviewIcon review={b.review} /></span>}
                  {b?.checks && <Badge tone={b.checks.tone} title="Checks that passed">{b.checks.label}</Badge>}
                </div>
              );
            })}
            {pr.prs.length === 0 && <Button size="sm" onClick={() => void openPr(r)}>Open</Button>}
          </div>
        </Card>
      )}
      {running && (
        <Card title="Port forwards" icon={<Network size={14} />}>
          {forwards?.length ? <ForwardList r={r} forwards={forwards} /> : <p className="muted">No active forwards</p>}
          <ForwardForm r={r} />
        </Card>
      )}
      <div className="row">
        <span className="spacer" />
        <Button size="sm" variant="danger" icon={<Trash2 size={13} />} onClick={() => void deleteInstance(r)}>Delete instance</Button>
      </div>
    </div>
  );
}

function Action({ icon, label, run, disabled }: { icon: React.ReactNode; label: string; run: () => void; disabled?: boolean }) {
  return (
    <button type="button" className="action" disabled={disabled} onClick={run}>
      {icon}
      <span>{label}</span>
    </button>
  );
}

// ---- dashboard -------------------------------------------------------------------

type Sort = "fleet" | "activity" | "cpu" | "memory";

export function DashboardPanel() {
  const fleets = useFleets();
  const runtime = useData((s) => s.runtime);
  const state = useData((s) => s.state);
  const [sort, setSort] = useState<Sort>("fleet");
  const all = fleets.flatMap((f) => f.instances.map((i) => {
    const rt = runtime[`${f.name}/${i.name}`];
    return { f, i, rt, stats: statsOf(i, rt) };
  }));
  const working = all.filter((x) => isRunning(x.i) && x.rt?.agentActivity === "AGENT_ACTIVITY_WORKING");
  const waiting = all.filter((x) => isRunning(x.i) && x.rt?.agentActivity === "AGENT_ACTIVITY_WAITING");
  const prs = all.filter((x) => (x.rt?.prStatus?.openCount ?? 0) > 0);
  if (!state) return <Loading what="Loading fleets…" />;
  if (!fleets.length) {
    return (
      <Empty icon={<Server size={22} />} title="Welcome to fleet" actions={<Button variant="primary" icon={<Plus size={15} />} onClick={() => newFleet()}>New fleet</Button>}>
        A fleet is a repository and the instances that work on it. Each instance is a dev container with its own checkout, shells and agents.
      </Empty>
    );
  }
  const sorted = (list: typeof all) =>
    [...list].sort((a, b) => {
      if (sort === "cpu") return (b.stats?.cpuMillicores ?? -1) - (a.stats?.cpuMillicores ?? -1);
      if (sort === "memory") return (b.stats?.memoryMb ?? -1) - (a.stats?.memoryMb ?? -1);
      const rank = (x: (typeof all)[number]) => (waiting.includes(x) ? 0 : working.includes(x) ? 1 : isBusy(x.i) ? 2 : isRunning(x.i) ? 3 : x.i.status === "INSTANCE_STATUS_FAILED" ? 4 : 5);
      return rank(a) - rank(b);
    });
  return (
    <div className="dashboard">
      <div className="tiles">
        <Tile label="Running" value={`${all.filter((x) => isRunning(x.i)).length}`} of={all.length} />
        <Tile label="Working" value={`${working.length}`} tone="success" />
        <Tile label="Waiting" value={`${waiting.length}`} tone={waiting.length ? "warning" : undefined} />
        <Tile label="Open PRs" value={`${prs.length}`} tone={prs.length ? "ship" : undefined} />
        <Tile label="CPU" value={cpu(all.reduce((n, x) => n + (x.stats?.cpuMillicores ?? 0), 0))} />
        <Tile label="Memory" value={memory(all.reduce((n, x) => n + (x.stats?.memoryMb ?? 0), 0))} />
      </div>
      <div className="row wrap dash-tools">
        <Segmented<Sort> value={sort} onChange={setSort} options={[{ value: "fleet", label: "By fleet" }, { value: "activity", label: "By activity" }, { value: "cpu", label: "By CPU" }, { value: "memory", label: "By memory" }]} />
        <span className="spacer" />
        <Button size="sm" variant="soft" icon={<Plus size={14} />} onClick={() => newFleet()}>New fleet</Button>
      </div>
      {sort === "fleet" ? (
        fleets.map((f) => (
          <section key={f.name} className="dash-fleet">
            <header onContextMenu={(e) => openMenu(e, fleetMenu(f))}>
              <h2>{f.name}</h2>
              <span className="faint truncate">{f.remote}</span>
              <span className="spacer" />
              <Button size="sm" variant="ghost" onClick={() => openFleet(f.name)}>Settings</Button>
              <Button size="sm" variant="ghost" icon={<Plus size={14} />} onClick={() => void newInstance(f.name)}>Instance</Button>
            </header>
            <div className="dash-grid">
              {f.instances.map((i) => <InstanceCard key={i.name} r={{ fleet: f.name, instance: i.name }} />)}
              {f.instances.length === 0 && <p className="muted">No instances yet</p>}
            </div>
          </section>
        ))
      ) : (
        <div className="dash-grid">
          {sorted(all).map((x) => <InstanceCard key={`${x.f.name}/${x.i.name}`} r={{ fleet: x.f.name, instance: x.i.name }} showFleet />)}
        </div>
      )}
    </div>
  );
}

function Tile({ label, value, of, tone }: { label: string; value: string; of?: number; tone?: string }) {
  return (
    <div className={cx("tile", tone && `tone-${tone} is-toned`)}>
      <span className="muted">{label}</span>
      <b>
        {value}
        {of !== undefined && <small className="faint"> / {of}</small>}
      </b>
    </div>
  );
}

function InstanceCard({ r, showFleet }: { r: Ref; showFleet?: boolean }) {
  const i = useInstance(r);
  const rt = useRuntime(r);
  const clusters = useData((s) => s.clusters);
  const job = useData((s) => s.jobs[refKey(r)]);
  const remote = useData((s) => !!s.conn?.remote);
  const state = useData((s) => s.state);
  const active = useActiveKey() === refKey(r);
  if (!i) return null;
  const { notes, unknown } = kubeNotes(i, rt, clusters?.find((c) => c.cluster?.id === i.kubeCluster), remote);
  const act = activity(i, rt, unknown);
  const stats = statsOf(i, rt, unknown);
  const st = STATUS[i.status];
  const prs = prBadges({ ...i, tag: "" }, rt?.prStatus);
  const sessions = isRunning(i) ? sessionGroups(i.name, rt, savedLayouts(state, r)).filter((g) => !g.dead).length + (rt?.desktops?.length ?? 0) : 0;
  const branch = branchOf(i, rt);
  return (
    <article data-instance={refKey(r)} className={cx("card dash-card", act === "waiting" && "is-waiting", active && "is-active")} onClick={() => select({ kind: "instance", ...r })} onDoubleClick={() => openInstance(r)} onContextMenu={(e) => openMenu(e, instanceMenu(r))}>
      <header className="row">
        <ActivityDot i={i} act={act} rt={rt} />
        <b className="truncate" style={{ color: colorVar(i.color) }}>{displayName(i)}</b>
        {showFleet && <span className="faint truncate">{r.fleet}</span>}
        <span className="spacer" />
        <span className={cx("status-text", `tone-${act === "question" ? "question" : act === "waiting" ? "warning" : st.tone}`)}>{act === "question" ? "Question" : act === "working" ? toolName(rt?.agentTool) : act === "waiting" ? "waiting" : st.word}</span>
      </header>
      <div className="row faint">
        {branch && <><GitBranch size={12} /><span className="truncate">{branch}</span></>}
        <span className="spacer" />
        <BackendIcon backend={i.backend} size={12} />
      </div>
      {i.tag && <div className="row faint"><Tag size={12} /><span className="truncate">{i.tag}</span></div>}
      {job && isBusy(i) && <div className="muted">{stepLabel(job.currentStep)}…</div>}
      {(i.error || notes.length > 0) && <div className="note truncate" data-tip={i.error || notes.join("\n")}>{notes.join(" · ") || i.error}</div>}
      <div className="row wrap">
        <PrBadges r={r} badges={prs} prs={rt?.prStatus?.prs ?? []} checks />
        {sessions > 0 && <Badge>{sessions === 1 ? "1 session" : `${sessions} sessions`}</Badge>}
        <span className="spacer" />
        {stats && <span className="faint">{cpu(stats.cpuMillicores)} · {memory(stats.memoryMb)}</span>}
      </div>
      <footer className="row">
        <Button size="sm" variant="soft" icon={<SquareTerminal size={13} />} onClick={(e) => (e.stopPropagation(), openInstance(r))}>Shell</Button>
        <IconButton size="sm" tip={isRunning(i) ? "Stop" : "Start"} icon={isRunning(i) ? <Square size={13} /> : <Play size={13} />} disabled={isBusy(i)} onClick={(e) => (e.stopPropagation(), toggleInstance(r))} />
        <IconButton size="sm" tip="VS Code" icon={<Code2 size={13} />} disabled={!isRunning(i)} onClick={(e) => (e.stopPropagation(), void openEditor(r))} />
        <IconButton size="sm" tip="Browser" icon={<Globe size={13} />} disabled={!isRunning(i)} onClick={(e) => (e.stopPropagation(), void openBrowser(r))} />
        <span className="spacer" />
        <IconButton size="sm" tip="More" icon={<span>⋯</span>} onClick={(e) => openMenu(e.currentTarget, instanceMenu(r))} />
      </footer>
    </article>
  );
}

// ---- activity ----------------------------------------------------------------------

export function ActivityPanel({ api, params }: IDockviewPanelProps<{ tab?: ActivityTab; at?: number }>) {
  const jobs = useJobs((s) => s.jobs);
  const active = useData((s) => s.jobs);
  const messages = useUI((s) => s.messages);
  const [tab, setTab] = useState<ActivityTab>(params.tab ?? "jobs");
  // The bell asks for a tab each time it is clicked.
  useEffect(() => {
    if (params.tab) setTab(params.tab);
  }, [params.tab, params.at]);
  const unread = useUnread().length;
  const [open, setOpen] = useState<number>();
  const at = useActiveKey();
  const visible = useVisible(api);
  const clear = () => (tab === "jobs" ? clearJobs() : useUI.setState({ messages: [] }));
  const others = Object.values(active).filter((a) => !jobs.some((j) => !j.desktop && j.state === "running" && j.fleet === a.fleet && j.instance === a.instance));
  return (
    <div className="activity">
      <div className="row activity-tools">
        <Segmented value={tab} onChange={setTab} options={[{ value: "jobs", label: `Jobs${jobs.length ? ` ${jobs.length}` : ""}` }, { value: "runs", label: <>Workflow Runs{unread > 0 && <span className="tab-count" data-unread>{unread}</span>}</>, tip: unread ? `${unread} ${unread === 1 ? "notification" : "notifications"} not read` : undefined }, { value: "messages", label: "Messages" }]} />
        <span className="spacer" />
        {tab === "runs" && unread > 0 && (
          <>
            <Button size="sm" variant="ghost" className="when-wide" icon={<CheckCheck size={14} />} onClick={markAllRead}>Mark all read</Button>
            <IconButton size="sm" tip="Mark all read" className="when-narrow" icon={<CheckCheck size={15} />} onClick={markAllRead} />
          </>
        )}
        {tab !== "runs" && (
          <>
            <Button size="sm" variant="ghost" className="when-wide" onClick={clear}>Clear</Button>
            <IconButton size="sm" tip="Clear" className="when-narrow" icon={<ListX size={15} />} onClick={clear} />
          </>
        )}
      </div>
      <div className="activity-list selectable">
        {tab === "runs" ? (
          <AllRuns visible={visible} />
        ) : tab === "messages" ? (
          <>
            {messages.map((m) => (
              <div key={m.id} className="activity-row">
                <Dot tone={m.level === "error" ? "danger" : m.level === "info" ? "neutral" : m.level} />
                <span className="faint mono">{new Date(m.at).toLocaleTimeString()}</span>
                <span className="grow wrap-text">{m.text}</span>
                <IconButton size="sm" tip="Copy" icon={<Copy size={12} />} onClick={() => void copyText(m.text)} />
              </div>
            ))}
            {messages.length === 0 && <Empty icon={<History size={20} />} title="No messages" />}
          </>
        ) : (
          <>
            {others.map((a) => (
              <div key={a.jobId} className={cx("activity-row", a.instance && "is-clickable", refKey(a) === at && "is-active")} onClick={() => goTo(a)}>
                <Spinner size={12} />
                <span className="grow">{a.kind.replace("JOB_KIND_", "").toLowerCase()} {a.fleet}{a.instance ? `/${a.instance}` : ""}</span>
                <span className="muted">{stepLabel(a.currentStep)}</span>
                <span className="faint">{duration(a.startedAt)}</span>
              </div>
            ))}
            {jobs.map((j) => (
              <JobRow key={j.id} j={j} open={open === j.id} onToggle={() => setOpen(open === j.id ? undefined : j.id)} />
            ))}
            {jobs.length + others.length === 0 && <Empty icon={<Activity size={20} />} title="No jobs yet">Creating, starting and rebuilding instances shows up here.</Empty>}
          </>
        )}
      </div>
    </div>
  );
}

/** Makes a job's instance the active one, if it is there. */
function goTo(r: Ref): void {
  if (data().state?.fleets[r.fleet]?.instances.some((i) => i.name === r.instance)) select({ kind: "instance", fleet: r.fleet, instance: r.instance });
}

function JobRow({ j, open, onToggle }: { j: Job; open: boolean; onToggle: () => void }) {
  const active = useActiveKey() === refKey(j);
  const tone = j.state === "done" ? "success" : j.state === "failed" ? "danger" : "neutral";
  return (
    <div className="job">
      <div className={cx("activity-row is-clickable", active && "is-active")} onClick={() => (onToggle(), goTo(j))}>
        {j.state === "running" ? <Spinner size={12} /> : <Dot tone={tone} />}
        <span className="grow truncate">{j.title}</span>
        <span className={cx("truncate", j.error ? "tone-text-danger" : "muted")}>{j.state === "running" ? j.step : j.error || j.state}</span>
        {j.percent !== undefined && <span className="faint">{Math.round(j.percent)}%</span>}
        <span className="faint">{duration(new Date(j.startedAt).toISOString(), j.endedAt ? new Date(j.endedAt).toISOString() : undefined)}</span>
      </div>
      {open && (
        <pre className="job-log">
          {j.log.length ? j.log.map((l, i) => <div key={i} className={l.level === "LOG_LEVEL_ERROR" ? "tone-text-danger" : l.level === "LOG_LEVEL_WARN" ? "tone-text-warning" : l.level === "step" ? "muted" : undefined}>{l.text}</div>) : "No output yet"}
        </pre>
      )}
    </div>
  );
}

// ---- ports -------------------------------------------------------------------------

export function PortsPanel() {
  const forwards = useData((s) => s.forwards);
  const fleets = useFleets();
  const running = fleets.flatMap((f) => f.instances.filter(isRunning).map((i) => ({ fleet: f.name, instance: i.name })));
  const at = useActiveKey();
  const last = useRef("");
  const target = running.find((r) => refKey(r) === at) ?? running.find((r) => refKey(r) === last.current) ?? running[0];
  last.current = target ? refKey(target) : "";
  const active = Object.entries(forwards).filter(([, l]) => l.length);
  return (
    <div className="inspector">
      {active.map(([key, list]) => {
        const r = parseRef(key);
        return (
          <Card key={key} title={key} icon={<Network size={14} />} className={cx(key === at && "is-active")} onClick={key !== at ? () => select({ kind: "instance", ...r }) : undefined}>
            <ForwardList r={r} forwards={list} />
          </Card>
        );
      })}
      {active.length === 0 && <p className="muted">No active forwards</p>}
      {target && (
        <Card title="New forward">
          <Select value={refKey(target)} options={running.map((r) => ({ value: refKey(r), label: refKey(r) }))} onValue={(v) => select({ kind: "instance", ...parseRef(v) })} />
          <ForwardForm key={refKey(target)} r={target} />
          <p className="field-hint">Forwards listen on every interface of this machine and end with the GUI.</p>
        </Card>
      )}
    </div>
  );
}

// ---- logs --------------------------------------------------------------------------

/** Text that arrives; new lines keep the end in view unless scrolled away. */
export function LogView({ text, follow }: { text: string; follow: boolean }) {
  const ref = useRef<HTMLPreElement>(null);
  const stick = useRef(true);
  useEffect(() => {
    const el = ref.current;
    if (el && follow && stick.current) el.scrollTop = el.scrollHeight;
  }, [text, follow]);
  return (
    <pre
      ref={ref}
      className="log selectable"
      onScroll={(e) => {
        const el = e.currentTarget;
        stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 30;
      }}
    >
      {text}
    </pre>
  );
}

const MAX = 2_000_000;
// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\r(?!\n)/g;

export function LogsPanel({ params: r }: IDockviewPanelProps<Ref>) {
  const i = useInstance(r);
  const [source, setSource] = useState<"creation" | "container">("container");
  const [creation, setCreation] = useState("");
  const [text, setText] = useState("");
  const [follow, setFollow] = useState(true);
  const [state, setState] = useState("loading");
  const [filter, setFilter] = useState("");
  const [gen, setGen] = useState(0);
  const pending = i?.status === "INSTANCE_STATUS_FAILED" || i?.status === "INSTANCE_STATUS_CREATING";
  const job = useJobs((s) => s.jobs.find((j) => !j.desktop && j.fleet === r.fleet && j.instance === r.instance));
  useEffect(() => {
    if (pending) setSource("creation");
  }, [pending]);
  useEffect(() => {
    let alive = true;
    const load = () =>
      bridge()
        .call<{ text: string }>("logs.creation", { fleet: r.fleet, instance: r.instance })
        .then((x) => alive && setCreation(x.text.replace(ANSI, "")), () => undefined);
    void load();
    const t = pending && follow ? setInterval(load, 1500) : undefined;
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, [r.fleet, r.instance, pending, follow, gen]);
  useEffect(() => {
    if (source !== "container" || pending) return;
    setText("");
    setState("loading");
    let buf = "";
    let timer: ReturnType<typeof setTimeout> | undefined;
    const flush = () => {
      timer = undefined;
      const add = buf;
      buf = "";
      setText((t) => (t + add).slice(-MAX));
    };
    let alive = true;
    const stream: Stream = rpcStream("Logs", { fleet: r.fleet, instance: r.instance, follow }, (l) => {
      setState("streaming");
      buf += `${l.line.replace(ANSI, "")}\n`;
      timer ??= setTimeout(flush, 60);
    });
    stream.done.then(
      () => alive && setState("ended"),
      (e: unknown) => alive && setState(errorText(e)),
    );
    return () => {
      alive = false;
      stream.cancel();
      clearTimeout(timer);
    };
  }, [r.fleet, r.instance, source, pending, follow, gen]);
  const jobText = job?.log.map((l) => l.text).join("\n") ?? "";
  const whole = source === "creation" ? creation || jobText || "No creation log found." : text;
  const shown = filter ? whole.split("\n").filter((l) => l.toLowerCase().includes(filter.toLowerCase())).join("\n") : whole;
  return (
    <div className="logs">
      <div className="row logs-tools">
        <Segmented value={source} onChange={setSource} options={[{ value: "container", label: "Container", disabled: pending }, { value: "creation", label: "Creation" }]} />
        <input className="input" placeholder="Filter" value={filter} onChange={(e) => setFilter(e.target.value)} />
        <span className="faint truncate">{source === "container" && state !== "streaming" ? state : ""}</span>
        <span className="spacer" />
        <label className="row muted">Follow <Toggle checked={follow} onChange={setFollow} label="Follow" /></label>
        <IconButton tip="Reload" icon={<RotateCw size={14} />} onClick={() => setGen(gen + 1)} />
        <IconButton tip="Copy" icon={<Copy size={14} />} onClick={() => void copyText(shown).then(() => notify("success", "Copied the log"))} />
        <IconButton tip="Save…" icon={<AppWindow size={14} />} onClick={() => void host.saveText(`${r.fleet}-${r.instance}.log`, shown)} />
      </div>
      <LogView text={shown} follow={follow} />
    </div>
  );
}

// ---- terminals of their own --------------------------------------------------------

/** An instance shell, a shell in its application, or a workflow question. */
export function ShellPanel({ params, api }: IDockviewPanelProps<PanelParams["shell"]>) {
  const { fleet, instance, question, applicationTarget } = params;
  const t = useTerminal(() => new FleetTerminal({ method: "pty.attach", params: {
    fleet, instance, command: params.application && shellCommand(params.application),
    // Layouts keep the endpoint and container. The connection generation
    // belongs to this particular attach, even after restoring a layout.
    target: applicationTarget && { ...applicationTarget, gen: data().conn?.gen },
    session: question?.session ?? "", pane: question?.pane, containerId: question?.containerId, questionId: question?.questionId,
    runId: question?.runId, stage: question?.stage, round: question?.round,
  } }), api, (s) => {
    if (question && s.state === "exited" && s.exit.code !== 0) {
      api.close();
      openRuns(fleet, question.workflow, question.runId);
    }
  });
  if (!t.term) return null;
  return (
    <div className="pane is-only">
      <TermHost t={t.term} onMenu={() => termMenu(t.term!)} />
      <PaneOverlay state={t.state} t={t.term} onClose={() => api.close()} closeLabel="Close" />
    </div>
  );
}

/** A command that runs on this machine (doctor, logins, the updater…). */
type LocalProps = IDockviewPanelProps<{ kind: string; arg?: string; title: string; n: number }>;

/** How a tab's command starts: as its argument says, again from the start, or in
 * the conversation its agent was in. */
type Start = "run" | "over" | "resume";

const START_OVER = "A new conversation, from the first prompt";
const RESUME = "Go on with the conversation";

export function LocalPanel(p: LocalProps) {
  // A panel that a layout brought back waits: its command may install, log in
  // or update something.
  const [go, setGo] = useState<Start | undefined>(() => (p.params.kind === "daemon-log" || opened.has(p.api.id) ? "run" : undefined));
  const agent = p.params.kind === "agent";
  // An agent's tab starts by itself once. A layout or another daemon's
  // arrangement can make it again in the same run of the GUI, when its
  // conversation has begun and its id is taken: then it waits, too.
  useEffect(() => {
    if (agent) opened.delete(p.api.id);
  }, []);
  if (go) return <LocalTerminal {...p} start={go} />;
  const again = sessionOf(p.params.kind, p.params.arg) ? (
    <>
      <Button tip={START_OVER} onClick={() => setGo("over")}>Start over</Button>
      <Button variant="primary" tip={RESUME} onClick={() => setGo("resume")}>Resume</Button>
    </>
  ) : (
    <Button variant="primary" onClick={() => setGo("over")}>Run again</Button>
  );
  return (
    <Empty icon={<SquareTerminal size={20} />} title={p.params.title} actions={<><Button onClick={() => p.api.close()}>Close</Button>{again}</>}>
      {agent ? "Its agent ended with the terminal it ran in." : "It ran before the GUI was last closed."}
    </Empty>
  );
}

function LocalTerminal({ params, api, start }: LocalProps & { start: Start }) {
  const arg = useRef(params.arg ?? "");
  const [session, setSession] = useState(() => sessionOf(params.kind, arg.current));
  // Kept with the tab at once: nothing tells before the GUI is gone.
  const keep = (next: string) => {
    if (next === arg.current) return;
    arg.current = next;
    setSession(sessionOf(params.kind, next));
    api.updateParameters({ ...params, arg: next });
    storeDock();
  };
  const source = (how: Start) => {
    if (how === "over" && params.kind === "agent") keep(startOver(arg.current, data().app?.agent));
    return { kind: params.kind, arg: how === "resume" ? resuming(arg.current) : arg.current };
  };
  const make = () => {
    const term = new FleetTerminal({ method: "pty.local", params: source(start) });
    term.onSession = (id) => keep(following(arg.current, id));
    return term;
  };
  const t = useTerminal(make, api, (s) => {
    if (s.state !== "exited") return;
    localDone.get(api.id)?.(s.exit.code);
    void bridge().call("config.reload").catch(() => undefined);
    if (params.kind === "update") {
      if (s.exit.code === 0) {
        api.close();
        void leave(() => void bridge().call("app.relaunch").catch((e: unknown) => notify("error", `Update failed: ${errorText(e)}`)));
      } else notify("error", `Update failed: exit status ${s.exit.code}`);
    } else if (s.exit.code !== 0 && params.kind !== "daemon-log") notify("error", `Command error: ${s.exit.error || `exit status ${s.exit.code}`}`);
  });
  if (!t.term) return null;
  const run = (how: Start) => t.term?.reconnect(source(how));
  const ended = t.state.state === "exited" || t.state.state === "lost";
  const again = session
    ? [
        { label: "Resume", icon: <RotateCw size={14} />, tip: RESUME, disabled: !ended, run: () => run("resume") },
        { label: "Start over", tip: START_OVER, run: () => run("over") },
      ]
    : [{ label: "Run again", icon: <RotateCw size={14} />, run: () => run("over") }];
  return (
    <div className="pane is-only">
      <TermHost t={t.term} onMenu={() => termMenu(t.term!, again)} />
      {t.state.state === "exited" && (
        <div className="pane-bar">
          <Dot tone={t.state.exit.code === 0 ? "success" : "danger"} />
          {t.state.exit.code === 0 ? "Finished" : t.state.exit.error || `exited with code ${t.state.exit.code}`}
          <span className="spacer" />
          <Button size="sm" tip={session && START_OVER} onClick={() => run("over")}>{session ? "Start over" : "Run again"}</Button>
          {session && <Button size="sm" variant="primary" tip={RESUME} onClick={() => run("resume")}>Resume</Button>}
          <Button size="sm" variant={session ? "default" : "primary"} onClick={() => api.close()}>Close</Button>
        </div>
      )}
    </div>
  );
}

/** A command that runs on this machine, inside a dialog. */
export function LocalCommand({ kind, arg, onDone, onClose }: { kind: string; arg: string; onDone: (code: number) => void; onClose: () => void }) {
  const [term, setTerm] = useState<FleetTerminal>();
  const [state, setState] = useState<TermState>({ state: "connecting" });
  useEffect(() => {
    const t = new FleetTerminal({ method: "pty.local", params: { kind, arg } });
    t.onState = (s) => {
      setState(s);
      if (s.state === "exited") onDone(s.exit.code);
    };
    setTerm(t);
    setTimeout(() => t.focus(), 80);
    return () => t.dispose();
  }, [kind, arg]);
  return (
    <div className="local-command" onKeyDown={(e) => e.stopPropagation()}>
      {term && <TermHost t={term} onMenu={() => termMenu(term)} />}
      <div className="pane-bar">
        {state.state === "exited" ? state.exit.error || (state.exit.code === 0 ? "Finished" : `exited with code ${state.exit.code}`) : "Running on this machine"}
        <span className="spacer" />
        <Button size="sm" onClick={onClose}>Close</Button>
      </div>
    </div>
  );
}

/** A terminal's context menu, with what runs it again when that is not a plain reconnect. */
export function termMenu(t: FleetTerminal, again: MenuItem[] = [{ label: "Run again", icon: <RotateCw size={14} />, run: () => t.reconnect() }]): MenuItem[] {
  return [
    { label: "Copy", icon: <Copy size={14} />, hint: "Ctrl+Shift+C", disabled: !t.term.hasSelection(), run: () => void t.copy() },
    { label: "Paste", hint: "Ctrl+Shift+V", run: () => void t.pasteClipboard() },
    ...again,
  ];
}

export function useTerminal(make: () => FleetTerminal, api: IDockviewPanelProps["api"], onState?: (s: TermState) => void): { term?: FleetTerminal; state: TermState } {
  const [term, setTerm] = useState<FleetTerminal>();
  const [state, setState] = useState<TermState>({ state: "connecting" });
  useEffect(() => {
    const t = make();
    t.onState = (s) => {
      setState(s);
      onState?.(s);
    };
    setTerm(t);
    const remount = () => setTimeout(() => t.element.parentElement && t.mount(t.element.parentElement), 60);
    const subs = [api.onDidActiveChange((e) => e.isActive && setTimeout(() => t.focus(), 0)), api.onDidLocationChange(remount), api.onDidGroupChange(remount)];
    setTimeout(() => api.isActive && t.focus(), 80);
    return () => {
      subs.forEach((s) => s.dispose());
      t.dispose();
    };
  }, []);
  return { term, state };
}

