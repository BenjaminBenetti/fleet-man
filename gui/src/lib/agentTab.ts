// The conversation of a coding agent's tab, which is kept in the tab's argument:
// what a tab that ended goes on with, also after the GUI was closed.

/** What openAgent starts an agent with (the bridge's agentArg). */
interface AgentArg {
  prompt: string;
  dir: string;
  /** The agent it was started with, which alone can resume its conversation. */
  agent?: string;
  /** The conversation's id. Only of an agent that can resume one by it. */
  session?: string;
  resume?: boolean;
}

function read(arg: string | undefined): AgentArg | undefined {
  try {
    const a = JSON.parse(arg ?? "") as AgentArg | null;
    return a && typeof a === "object" ? a : undefined;
  } catch {
    return undefined;
  }
}

/** Whether the agent of this name takes an id for a new conversation. Codex picks
 * its own, which the bridge tells once the conversation has begun. */
const takesId = (agent: string | undefined) => agent === "Claude Code";

/** The conversation a local tab can go on with; undefined for one that has none. */
export const sessionOf = (kind: string, arg: string | undefined): string | undefined => (kind === "agent" ? read(arg)?.session || undefined : undefined);

/** The argument for a new conversation from the first prompt, with the agent there is now. */
export function startOver(arg: string, agent: string | undefined): string {
  const a = read(arg);
  if (!a) return arg;
  const { session: _, resume: __, agent: ___, ...rest } = a;
  return JSON.stringify({ ...rest, ...(agent && { agent }), ...(takesId(agent) && { session: crypto.randomUUID() }) });
}

/** The argument that goes on with the tab's conversation. It is for the run, not to keep. */
export const resuming = (arg: string): string => JSON.stringify({ ...read(arg), resume: true });

/** The argument once the agent is in conversation `session`. */
export function following(arg: string, session: string): string {
  const a = read(arg);
  return !a || a.session === session ? arg : JSON.stringify({ ...a, session });
}
