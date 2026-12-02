import { useEffect, useState } from "react";
import { errorText } from "../api/client";
import { createSession, groupsOf, openGroup } from "../actions/sessions";
import type { OpenOptions } from "../dock/dock";
import { refKey, type Ref } from "../lib/instance";
import { nextSessionName, sessionNameProblem } from "../lib/sessions";
import { useFleet } from "../store/data";
import { Button, CheckBox, cx, Field, Input, Spinner } from "../ui/basic";
import { ensureTmux } from "../term/tmux";
import { Dialog } from "../ui/overlay";
import { LayoutThumb } from "./layouts";

export function NewSessionDialog({ r, at, onClose }: { r: Ref; at?: OpenOptions; onClose: () => void }) {
  const presets = useFleet(r.fleet)?.settings?.layoutPresets ?? [];
  const [name, setName] = useState("");
  const [picked, setPreset] = useState("");
  const preset = presets.find((p) => p.name === picked);
  const [open, setOpen] = useState(true);
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  // tmux goes in while the user picks: the session needs it.
  const [installing, setInstalling] = useState(false);
  useEffect(() => {
    let alive = true;
    ensureTmux(r, () => alive && setInstalling(true)).then(
      () => alive && setInstalling(false),
      () => alive && setInstalling(false),
    );
    return () => {
      alive = false;
    };
  }, [r.fleet, r.instance]);
  const submit = async () => {
    setBusy(true);
    try {
      const gid = await createSession(r, name, preset);
      onClose();
      if (open) openGroup(r, gid, true, at);
    } catch (e) {
      setProblem(`Failed to create session: ${errorText(e)}`);
      setBusy(false);
    }
  };
  const auto = preset?.name ?? nextSessionName(groupsOf(r));
  return (
    <Dialog
      title="New session"
      subtitle={refKey(r)}
      onClose={onClose}
      onSubmit={() => void submit()}
      footer={
        <>
          <CheckBox checked={open} onChange={setOpen}>Open it</CheckBox>
          {installing && <span className="muted row"><Spinner size={12} /> Installing tmux…</span>}
          <div className="spacer" />
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" busy={busy} onClick={() => void submit()}>Create</Button>
        </>
      }
    >
      <Field label="Name" hint={`Empty names it ${auto}`} error={problem}>
        <Input data-autofocus maxLength={64} placeholder="session-name (or empty for auto)" value={name} onValue={(v) => (setName(v), setProblem(v && !preset ? sessionNameProblem(v, groupsOf(r)) : ""))} />
      </Field>
      {presets.length > 0 && (
        <Field label="Template">
          <div className="presets" role="radiogroup">
            <button type="button" role="radio" aria-checked={!preset} className={cx("preset", !preset && "is-on")} onClick={() => setPreset("")}>
              <LayoutThumb layout="" panes={1} />
              <span className="truncate">None</span>
            </button>
            {presets.map((p) => (
              <button key={p.name} type="button" role="radio" aria-checked={preset?.name === p.name} className={cx("preset", preset?.name === p.name && "is-on")} onClick={() => setPreset(p.name)}>
                <LayoutThumb layout={p.layout} panes={p.paneCommands.length} commands={p.paneCommands} />
                <span className="truncate">{p.name}</span>
              </button>
            ))}
          </div>
        </Field>
      )}
    </Dialog>
  );
}
