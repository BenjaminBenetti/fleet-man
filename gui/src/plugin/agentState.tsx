// How the agent in an instance does.
import type { Instance, InstanceRuntime, KubeClusterStatus } from "../api/proto.gen";
import { activity, refKey, type Activity, type Ref } from "../lib/instance";
import { kubeNotes } from "../lib/kube";
import { ActivityDot } from "../panels/explorer";
import { data, instanceIn, isRemote, useData, useInstance, useRuntime } from "../store/data";
import { useCluster } from "../store/kube";

const stateOf = (i: Instance | undefined, rt: InstanceRuntime | undefined, cluster: KubeClusterStatus | undefined, remote: boolean): Activity =>
  i ? activity(i, rt, kubeNotes(i, rt, cluster, remote).unknown) : "idle";

/** Whether an instance's agent is working, waits for its user, is neither, or
 * cannot be told. */
export function agentState(r: Ref): Activity {
  const i = instanceIn(data().state, r);
  return stateOf(i, data().runtime[refKey(r)], data().clusters?.find((c) => c.cluster?.id === i?.kubeCluster), isRemote());
}

export function useAgentState(r: Ref | undefined): Activity {
  const i = useInstance(r);
  return stateOf(i, useRuntime(r), useCluster(i?.kubeCluster ?? ""), useData((s) => !!s.conn?.remote));
}

/** The mark of an instance: its agent working or waiting, or its status. */
export function InstanceDot(r: Ref) {
  const i = useInstance(r);
  const act = useAgentState(r);
  const rt = useRuntime(r);
  return i ? <ActivityDot i={i} act={act} rt={rt} /> : null;
}
