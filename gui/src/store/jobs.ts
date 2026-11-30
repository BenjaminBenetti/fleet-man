// The jobs this GUI started, with the progress and log their streams carry.
// (Every client's jobs show on their instances' rows through ActiveJobs.)
import { create } from "zustand";
import { BridgeError, rpcStream, type DeepPartial, type Stream } from "../api/client";
import type { JobDone, JobEvent, ServerStreamMethods } from "../api/proto.gen";
import { stepLabel } from "../lib/instance";
import { onSwitch } from "./data";

export interface Job {
  id: number;
  title: string;
  fleet: string;
  instance: string;
  state: "running" | "done" | "failed" | "lost";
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

function patch(id: number, fn: (j: Job) => Partial<Job>): void {
  useJobs.setState((s) => ({ jobs: s.jobs.map((j) => (j.id === id ? { ...j, ...fn(j) } : j)) }));
}

export interface RunningJob {
  /** Settles when the daemon accepted the job, or refused it. */
  started: Promise<void>;
  /** Settles when the job ended; a failed one throws its error. */
  done: Promise<JobDone>;
}

/** Starts a job. Nothing here cancels one: the daemon runs it to its end. */
export function startJob<M extends JobMethod>(method: M, request: DeepPartial<ServerStreamMethods[M]["req"]>, title: string, ref: { fleet: string; instance: string }): RunningJob {
  const id = ++seq;
  useJobs.setState((s) => ({
    jobs: [{ id, title, ...ref, state: "running" as const, step: "", log: [], startedAt: Date.now() }, ...s.jobs].slice(0, 60),
  }));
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
