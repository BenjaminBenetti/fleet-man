import { create } from "zustand";
import { bridge, errorText } from "../api/client";

/** The install left for a terminal (the deps-install local command). */
export interface InstallTerminal {
  id: string;
  name: string;
  /** Tells one run from the next, of the same tool too. */
  n: number;
}

/** Installs of tools on this machine (the bridge's deps.install), one at a time. */
interface Installs {
  /** The tool being installed. */
  running?: string;
  /** What the last install ran and printed, and for which tool. */
  output?: { id: string; lines: string[] };
  /** The last failure of each tool's install. */
  failed: Record<string, string>;
  /** Counts finished installs, for lists to check again. */
  finished: number;
  /** Whether a dialog shows the terminal of an install beside itself. */
  side: boolean;
  /** The install that goes on in the terminal beside that dialog. */
  terminal?: InstallTerminal;
}

export const useInstalls = create<Installs>(() => ({ failed: {}, finished: 0, side: false }));

const KEEP_LINES = 200;
let runs = 0;

/**
 * Installs tool id with this machine's package manager. Where it needs a
 * password and there's no prompt for one, it goes on in a terminal that asks:
 * beside the dialog that shows one (`side`), else in `elsewhere`.
 */
export async function installTool(id: string, name: string, elsewhere: (id: string, done: () => void) => void): Promise<void> {
  if (useInstalls.getState().running) return;
  useInstalls.setState((s) => ({ running: id, output: { id, lines: [] }, failed: { ...s.failed, [id]: "" } }));
  let terminal = false;
  const stream = bridge().stream<{ line?: string; terminal?: boolean }>("deps.install", { id }, {
    event: (e) => {
      if (e.line) {
        const line = e.line;
        useInstalls.setState((s) => ({ output: { id, lines: [...(s.output?.id === id ? s.output.lines : []), line].slice(-KEEP_LINES) } }));
      }
      if (e.terminal) terminal = true;
    },
  });
  try {
    await stream.done;
  } catch (e) {
    useInstalls.setState((s) => ({ failed: { ...s.failed, [id]: errorText(e) } }));
  }
  if (terminal && useInstalls.getState().side) {
    // Still running, in the terminal beside the dialog, till it ends.
    useInstalls.setState((s) => ({ terminal: { id, name, n: ++runs }, finished: s.finished + 1 }));
    return;
  }
  useInstalls.setState((s) => ({ running: undefined, finished: s.finished + 1 }));
  if (terminal) elsewhere(id, () => useInstalls.setState((s) => ({ finished: s.finished + 1 })));
}

/** The terminal beside the dialog ended its install, or was closed. */
export function terminalEnded(close: boolean): void {
  useInstalls.setState((s) => ({
    running: s.terminal && s.running === s.terminal.id ? undefined : s.running,
    finished: s.finished + 1,
    terminal: close ? undefined : s.terminal,
  }));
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
