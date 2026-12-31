// The jobs this GUI started, with the progress and log their streams carry.
// (Every client's jobs show on their instances' rows through ActiveJobs.)
import { create } from "zustand";
import { BridgeError, errorText, rpcStream, type DeepPartial, type Stream } from "../api/client";
import type { DesktopEnvironment, DesktopSession, JobDone, JobEvent, ServerStreamMethods } from "../api/proto.gen";
import { refKey, stepLabel, type Ref } from "../lib/instance";
import { onSwitch } from "./data";

export interface Job {
  id: number;
  title: string;
  fleet: string;
  instance: string;
  state: "running" | "done" | "failed" | "lost" | "canceled";
  desktop?: boolean;
  step: string;
  percent?: number;
  log: { text: string; level: string }[];
  startedAt: number;
  endedAt?: number;
  error?: string;
}

interface Jobs {
  jobs: Job[];
}

export const useJobs = create<Jobs>(() => ({ jobs: [] }));

type JobMethod = "CreateInstance" | "DestroyInstance" | "StartInstance" | "StopInstance" | "CloneInstance" | "RebuildInstance";

const MAX_LOG = 2000;
let seq = 0;

// Limit history without evicting an install while other sessions start.
const recentOrRunning = (job: Job, index: number) => index < 60 || job.state === "running";

function patch(id: number, fn: (j: Job) => Partial<Job>): void {
  useJobs.setState((s) => ({ jobs: s.jobs.map((j) => (j.id === id ? { ...j, ...fn(j) } : j)).filter(recentOrRunning) }));
}

export interface RunningJob {
  /** Settles when the daemon accepted the job, or refused it. */
  started: Promise<void>;
  /** Settles when the job ended; a failed one throws its error. */
  done: Promise<JobDone>;
}

function addJob(title: string, ref: Ref, desktop = false): number {
  const id = ++seq;
  useJobs.setState((s) => ({
    jobs: [{ id, title, fleet: ref.fleet, instance: ref.instance, desktop, state: "running" as const, step: "", log: [], startedAt: Date.now() }, ...s.jobs].filter(recentOrRunning),
  }));
  return id;
}

/** Give an install that can take several minutes a home in Activity, even
 * after the user puts the new-session dialog in the background. */
export async function createDesktopJob(ref: Ref, environment: DesktopEnvironment, name: string, progress: (step: string, launching: boolean) => void, signal: AbortSignal): Promise<DesktopSession | undefined> {
  const request = { fleet: ref.fleet, instance: ref.instance, environment: environment.id, name: name.trim() };
  const title = (label: string) => `Create ${environment.name} desktop${label ? " " + label : ""} in ${refKey(ref)}`;
  const id = addJob(title(request.name), ref, true);
  let ready: DesktopSession | undefined;
  let launching = false;
  const stream = rpcStream("CreateDesktop", request, (event) => {
    if (event.launching) launching = true;
    if (event.step) {
      progress(event.step, launching);
      patch(id, (j) => ({ step: event.step, log: push(j.log, event.step, "step") }));
    }
    if (event.ready) ready = event.ready;
  });
  const cancel = () => { if (!launching && !ready) stream.cancel(); };
  signal.addEventListener("abort", cancel);
  try {
    await stream.done;
    if (!ready && !launching && signal.aborted) {
      patch(id, () => ({ state: "canceled", endedAt: Date.now() }));
      return;
    }
    if (!ready) throw new Error("The daemon ended the request before the desktop was ready");
    const completed = title(ready.name);
    patch(id, () => ({ state: "done", title: completed, endedAt: Date.now() }));
    return ready;
  } catch (e) {
    patch(id, (j) => ({ state: "failed", endedAt: Date.now(), error: errorText(e), log: push(j.log, errorText(e), "LOG_LEVEL_ERROR") }));
    throw e;
  } finally {
    signal.removeEventListener("abort", cancel);
  }
}

/** Starts an instance job. The daemon runs it to its end. */
export function startJob<M extends JobMethod>(method: M, request: DeepPartial<ServerStreamMethods[M]["req"]>, title: string, ref: Ref): RunningJob {
  const id = addJob(title, ref);
  let accept!: () => void;
  let refuse!: (e: unknown) => void;
  const started = new Promise<void>((res, rej) => {
    accept = res;
    refuse = rej;
  });
  let result: JobDone | undefined;
  const stream: Stream = rpcStream(method, request, (e: JobEvent) => {
    accept();
    if (e.progress) {
      const p = e.progress;
      patch(id, (j) => ({ step: p.message || stepLabel(p.step), percent: p.percent, log: p.message ? push(j.log, `— ${p.message}`, "step") : j.log }));
    }
    if (e.log) {
      const l = e.log;
      patch(id, (j) => ({ log: push(j.log, l.line, l.level) }));
    }
    if (e.done) {
      result = e.done;
      stream.cancel();
      finish(e.done);
    }
  });
  let settle!: (d: JobDone) => void;
  let fail!: (e: unknown) => void;
  const done = new Promise<JobDone>((res, rej) => {
    settle = res;
    fail = rej;
  });
  const finish = (d: JobDone) => {
    patch(id, () => ({ state: d.success ? "done" : "failed", error: d.error, endedAt: Date.now(), percent: undefined }));
    if (d.success) settle(d);
    else fail(new Error(d.error || `${title} failed`));
  };
  stream.done.then(
    () => {
      accept();
      if (!result) lost(new Error("the connection to the daemon ended; the job keeps running there"));
    },
    (e: unknown) => {
      refuse(e);
      lost(e);
    },
  );
  const lost = (e: unknown) => {
    const refused = e instanceof BridgeError && e.code !== "Unavailable" && e.code !== "Canceled";
    patch(id, () => ({ state: refused ? "failed" : "lost", error: e instanceof Error ? e.message : String(e), endedAt: Date.now() }));
    fail(e);
  };
  started.catch(() => undefined);
  done.catch(() => undefined);
  return { started, done };
}

function push(log: Job["log"], text: string, level: string): Job["log"] {
  if (!text) return log;
  return [...log, { text, level }].slice(-MAX_LOG);
}

export function clearJobs(): void {
  useJobs.setState((s) => ({ jobs: s.jobs.filter((j) => j.state === "running") }));
}

onSwitch(() => useJobs.setState({ jobs: [] }));
