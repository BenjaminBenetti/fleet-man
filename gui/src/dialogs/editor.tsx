import { useState } from "react";
import { bridge, errorText } from "../api/client";
import { copyText } from "../api/host";
import type { EditorPlan } from "../actions/instances";
import { displayName, type Ref } from "../lib/instance";
import { currentInstance } from "../store/data";
import { notify } from "../store/ui";
import { Button } from "../ui/basic";
import { Dialog } from "../ui/overlay";

/** Asks before the one line VS Code's Remote-SSH needs goes into ~/.ssh/config. */
export function EditorConsentDialog({ r, plan, onClose }: { r: Ref; plan: EditorPlan; onClose: () => void }) {
  const [manual, setManual] = useState(false);
  const [busy, setBusy] = useState(false);
  const allow = async () => {
    setBusy(true);
    try {
      await bridge().call("editor.open", { ...r, allowInclude: true });
      const i = currentInstance(r);
      notify("success", `Opened VS Code for ${i ? displayName(i) : r.instance}`);
      onClose();
    } catch (e) {
      notify("error", `VS Code error: ${errorText(e)}`);
      setBusy(false);
    }
  };
  const cancel = () => {
    notify("info", "Cancelled: ~/.ssh/config is unchanged");
    onClose();
  };
  return (
    <Dialog
      title="Open in VS Code"
      onClose={cancel}
      onSubmit={() => void allow()}
      footer={
        <>
          <Button variant="ghost" onClick={cancel}>Cancel</Button>
          <Button onClick={() => (manual ? void copyText(plan.manual).then(() => notify("success", "Copied the steps")) : setManual(true))}>{manual ? "Copy steps" : "Show manual steps"}</Button>
          <Button variant="primary" busy={busy} onClick={() => void allow()}>Allow and open</Button>
        </>
      }
    >
      <p>Kubernetes and remote instances open via VS Code Remote-SSH.</p>
      <p>Fleet will add one line to ~/.ssh/config:</p>
      <pre className="code selectable">{plan.includeLine}</pre>
      <p className="muted">
        Hosts {plan.hostPattern} route through <code>fleet {plan.proxy}</code>. Extensions from devcontainer.json install on first connect.
      </p>
      {manual && <pre className="code selectable">{plan.manual}</pre>}
    </Dialog>
  );
}
