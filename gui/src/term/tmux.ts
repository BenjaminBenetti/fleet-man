// tmux in an instance, which its sessions run in. Each pane's attach would
// install it when it is missing, but the panes of a session that comes back
// attach together and their installs race for the package manager: it is
// installed once, before them.
import { bridge, errorText } from "../api/client";
import { refKey, type Ref } from "../lib/instance";
import { currentInstance } from "../store/data";
import { notify } from "../store/ui";

interface Check {
  done: Promise<void>;
  ok: boolean;
  installing: boolean;
  /** Told when the install starts. */
  waiting: Set<() => void>;
}

/** Checks by instance and its container: a rebuilt one lacks tmux again. */
const checks = new Map<string, Check>();

const keyOf = (r: Ref) => `${refKey(r)}@${currentInstance(r)?.containerId ?? ""}`;

/** A Kubernetes pod gets the tmux fleet bundles from the daemon, which never
 * runs a package manager in it. */
const skipped = (r: Ref) => currentInstance(r)?.backend === "BACKEND_TYPE_KUBERNETES";

/** Resolves once tmux runs in the instance, installing it first when it is
 * missing; onInstalling runs if that is being done. */
export function ensureTmux(r: Ref, onInstalling?: () => void): Promise<void> {
  if (skipped(r)) return Promise.resolve();
  const key = keyOf(r);
  let c = checks.get(key);
  if (!c) {
    const check: Check = { done: Promise.resolve(), ok: false, installing: false, waiting: new Set() };
    check.done = new Promise<void>((resolve, reject) => {
      const s = bridge().stream<{ installing?: boolean }>("tmux.ensure", { fleet: r.fleet, instance: r.instance }, {
        event: (e) => {
          if (!e.installing) return;
          check.installing = true;
          notify("info", `Installing tmux in ${refKey(r)}…`);
          check.waiting.forEach((fn) => fn());
          check.waiting.clear();
        },
      });
      s.done.then(
        () => {
          check.ok = true;
          check.waiting.clear();
          resolve();
        },
        (e: unknown) => {
          // A failure is not kept: the next one tries again.
          checks.delete(key);
          check.waiting.clear();
          reject(new Error(`tmux is not in ${refKey(r)}: ${errorText(e)}`));
        },
      );
    });
    checks.set(key, check);
    c = check;
  }
  if (onInstalling && c.installing && !c.ok) onInstalling();
  else if (onInstalling && !c.ok) c.waiting.add(onInstalling);
  return c.done;
}

/** Whether tmux is known to run in the instance. */
export function hasTmux(r: Ref): boolean {
  return skipped(r) || !!checks.get(keyOf(r))?.ok;
}
