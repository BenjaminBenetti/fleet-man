import type { Instance } from "../../api/proto.gen";
import { displayName, isRunning, isStopped, STATUS } from "../../lib/instance";
import type { ComposeFile, Sources } from "../model";
import { cleanText } from "../shared/clean";
import type { Live } from "../streams";
import { clusterProgress } from "./notices";

/** Why there is no map to show. Each one has its own words and its own way out. */
export type Situation =
  | { state: "no-instance" }
  | { state: "instance-stopped"; instance: string }
  | { state: "instance-starting"; instance: string; step?: string; rebuilding?: boolean }
  | { state: "instance-unavailable"; instance: string; word: string; error?: string }
  | { state: "disconnected" | "unsupported" }
  | { state: "no-engine"; instance: string; detail?: string }
  | { state: "nothing-running"; files: ComposeFile[]; ready?: Ready; before?: boolean }
  | { state: "denied"; user: string; socket?: string; detail?: string }
  | { state: "cluster-off"; cluster: string; detail?: string; canStart?: boolean }
  | { state: "cluster-starting"; cluster: string; progress: string }
  | { state: "helper-starting"; step?: string }
  | { state: "helper-failed"; error: string };

interface Ready { docker: boolean; cluster?: string }

/** The last container has gone. Only claim what the sources prove. */
export const emptied = (s: Sources, files: ComposeFile[] = []): Situation => ({
  state: "nothing-running", files, before: !s.files?.length,
  ready: { docker: s.engine === "own" || s.engine === "shared", cluster: s.clusters?.find((c) => c.state === "on")?.name },
});

export function situationOf(i: Instance | undefined, live: Live, step?: string): Situation | undefined {
  if (!i) return { state: "no-instance" };
  const instance = displayName(i);
  if (isStopped(i)) return { state: "instance-stopped", instance };
  if (!isRunning(i)) {
    switch (i.status) {
      case "INSTANCE_STATUS_CREATING":
      case "INSTANCE_STATUS_STARTING":
      case "INSTANCE_STATUS_CLONING":
      case "INSTANCE_STATUS_REBUILDING":
        return { state: "instance-starting", instance, step, rebuilding: i.status === "INSTANCE_STATUS_REBUILDING" };
      default:
        return { state: "instance-unavailable", instance, word: STATUS[i.status]?.word ?? "unknown", error: cleanText(i.error ?? "") };
    }
  }
  if (live.unsupported) return { state: "unsupported" };
  if (live.app.nodes.length) return; // The last picture, with a banner if stale.
  if (live.lost) return { state: "disconnected" };
  if (live.trying) return { state: "helper-starting" };
  const s = live.sources;
  if (s.helper === "starting") return { state: "helper-starting", step: s.detail };
  if (s.helper === "failed") return { state: "helper-failed", error: s.detail || "The helper stopped without a message." };
  if (s.engine === "denied") return { state: "denied", user: s.user || "the current user", socket: s.socket, detail: s.detail };
  const off = s.clusters?.find((c) => c.state === "off" && (c.canStart || c.starting)) ?? s.clusters?.find((c) => c.state === "off");
  if (off && !s.clusters?.some((c) => c.state === "on") && !s.files?.length) {
    const progress = clusterProgress(off, live.busy);
    if (progress) return { state: "cluster-starting", cluster: off.name, progress };
    return { state: "cluster-off", cluster: off.name, detail: off.detail, canStart: off.canStart };
  }
  if (s.engine === "none" && !s.clusters?.some((c) => c.state === "on")) return { state: "no-engine", instance, detail: s.detail || undefined };
  return emptied(s, s.files);
}
