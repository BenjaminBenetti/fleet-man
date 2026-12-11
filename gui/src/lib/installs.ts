import { create } from "zustand";
import { bridge, errorText } from "../api/client";

/** Installs of tools on this machine (the bridge's deps.install), one at a time. */
interface Installs {
  /** The tool being installed. */
  running?: string;
  /** What the last install ran and printed, and for which tool. */
  output?: { id: string; lines: string[] };
  /** Tools whose install went on in a terminal window, where sudo asks. */
  inTerminal: Record<string, boolean>;
  /** The last failure of each tool's install. */
  failed: Record<string, string>;
  /** Counts finished installs, for lists to check again. */
  finished: number;
}

export const useInstalls = create<Installs>(() => ({ inTerminal: {}, failed: {}, finished: 0 }));

const KEEP_LINES = 200;

/** Installs tool id with this machine's package manager, as root. */
export async function installTool(id: string): Promise<void> {
  if (useInstalls.getState().running) return;
  useInstalls.setState((s) => ({ running: id, output: { id, lines: [] }, failed: { ...s.failed, [id]: "" }, inTerminal: { ...s.inTerminal, [id]: false } }));
  const stream = bridge().stream<{ line?: string; terminal?: boolean }>("deps.install", { id }, {
    event: (e) => {
      if (e.line) {
        const line = e.line;
        useInstalls.setState((s) => ({ output: { id, lines: [...(s.output?.id === id ? s.output.lines : []), line].slice(-KEEP_LINES) } }));
      }
      if (e.terminal) useInstalls.setState((s) => ({ inTerminal: { ...s.inTerminal, [id]: true } }));
    },
  });
  try {
    await stream.done;
  } catch (e) {
    useInstalls.setState((s) => ({ failed: { ...s.failed, [id]: errorText(e) } }));
  } finally {
    useInstalls.setState((s) => ({ running: undefined, finished: s.finished + 1 }));
  }
}

/** Opens a terminal window in which Claude Code installs tool id. */
export function aiInstallTool(id: string): Promise<void> {
  return bridge().call("deps.ai", { id });
}

export interface Requirement {
  required?: boolean;
  found: boolean;
}

/** Whether every required tool is there and works. */
export function requirementsMet(deps: readonly Requirement[] | undefined): boolean {
  return !!deps && deps.every((d) => !d.required || d.found);
}
