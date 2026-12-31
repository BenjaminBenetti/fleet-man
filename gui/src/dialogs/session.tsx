import { CheckCircle2, Download, Monitor, SquareTerminal } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { errorText } from "../api/client";
import type { ListDesktopEnvironmentsReply } from "../api/proto.gen";
import { listDesktopEnvironments, openDesktop } from "../actions/desktops";
import { createSession, groupsOf, openGroup } from "../actions/sessions";
import type { OpenOptions } from "../dock/dock";
import { openFleet } from "../dock/open";
import { chooseDesktop, desktopNameProblem, nextDesktopName } from "../lib/desktops";
import { isRunning, refKey, type Ref } from "../lib/instance";
import { nextSessionName, sessionNameProblem } from "../lib/sessions";
import { data, onSwitch, useFleet, useInstance, useRuntime } from "../store/data";
import { createDesktopJob } from "../store/jobs";
import { notify } from "../store/ui";
import { Button, Callout, CheckBox, cx, Field, Input, radioKeys, Segmented, Select, Spinner } from "../ui/basic";
import { Dialog } from "../ui/overlay";
import { LayoutThumb } from "./layouts";

type Mode = "terminal" | "desktop";

export function NewSessionDialog({ r, at, onClose }: { r: Ref; at?: OpenOptions; onClose: () => void }) {
  const presets = useFleet(r.fleet)?.settings?.layoutPresets ?? [];
  const instance = useInstance(r);
  const sessions = useRuntime(r)?.desktops ?? [];
  const [name, setName] = useState("");
  const [mode, setMode] = useState<Mode>("terminal");
  const [picked, setPreset] = useState("");
  const preset = presets.find((p) => p.name === picked);
  const [open, setOpen] = useState(true);
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const [launching, setLaunching] = useState(false);
  const [step, setStep] = useState("");
  const [catalog, setCatalog] = useState<ListDesktopEnvironmentsReply>();
  const [checkError, setCheckError] = useState("");
  const [retry, setRetry] = useState(0);
  const [choice, setChoice] = useState("");
  const nameInput = useRef<HTMLInputElement>(null);
  const backgroundButton = useRef<HTMLButtonElement>(null);
  const abort = useRef<AbortController>(undefined);
  const background = useRef(false);
  const desktop = mode === "desktop";
  const environment = chooseDesktop(catalog?.environments ?? [], choice);

  useEffect(() => onSwitch(onClose), [onClose]);
  useEffect(() => {
    // Submitting disables the focused field. Keep Tab and Escape in the dialog.
    if (busy) backgroundButton.current?.focus();
    else nameInput.current?.focus();
  }, [busy]);
  // Opening the dialog installs nothing. Probe desktops only after switching
  // modes, and run tmux setup only when creating a terminal.
  useEffect(() => {
    setCatalog(undefined);
    setCheckError("");
    if (!desktop || !isRunning(instance)) return;
    let alive = true;
    listDesktopEnvironments(r).then(
      (result) => alive && setCatalog(result),
      (err: unknown) => alive && setCheckError(errorText(err)),
    );
    return () => { alive = false; };
  }, [r.fleet, r.instance, instance?.containerId, instance?.status, desktop, retry]);

  const changeMode = (next: Mode) => {
    if (busy) return;
    setMode(next);
    setProblem("");
  };
  const auto = desktop ? environment && nextDesktopName(sessions, environment.id) : preset?.name ?? nextSessionName(groupsOf(r));
  const invalid = desktop ? desktopNameProblem(name, sessions)
    : name.trim().length > 64 ? "A session name can have up to 64 characters"
    : name.trim() && !preset ? sessionNameProblem(name.trim(), groupsOf(r)) : "";
  const blocked = busy || !isRunning(instance) || !!invalid || (desktop && (!environment || !!environment.unavailableReason));
  const dismiss = () => {
    background.current = busy;
    onClose();
  };
  const submit = async () => {
    if (blocked) return;
    const gen = data().conn?.gen;
    setProblem("");
    setBusy(true);
    try {
      if (desktop && environment) {
        const controller = new AbortController();
        abort.current = controller;
        setStep(`Preparing ${environment.name}…`);
        const d = await createDesktopJob(r, environment, name, (text, started) => {
          setStep(text);
          setLaunching(started);
        }, controller.signal);
        if (!d || data().conn?.gen !== gen) return;
        if (!background.current) onClose();
        notify("success", `Desktop ${d.name} is ready in ${refKey(r)}`);
        if (open) openDesktop(r, d, background.current ? { ...at, inactive: true } : at);
      } else {
        const gid = await createSession(r, name, preset, () => setStep("Installing tmux…"));
        if (data().conn?.gen !== gen) return;
        if (!background.current) onClose();
        if (open) openGroup(r, gid, true, at);
      }
    } catch (e) {
      if (data().conn?.gen !== gen) return;
      const message = `Could not create ${desktop ? "desktop" : "session"}. ${errorText(e)}`;
      if (background.current) notify("error", message);
      else setProblem(message);
      setBusy(false);
      setLaunching(false);
      setStep("");
    }
  };

  return (
    <Dialog
      title="New session"
      className="session-dialog"
      subtitle={refKey(r)}
      onClose={dismiss}
      onSubmit={() => void submit()}
      onKeyDown={(e) => {
        if (e.ctrlKey && !e.altKey && !e.metaKey && !e.shiftKey && e.key.toLowerCase() === "t") {
          e.preventDefault();
          if (!e.repeat && !busy) {
            changeMode(desktop ? "terminal" : "desktop");
            nameInput.current?.focus();
          }
        }
      }}
      footer={
        <>
          <CheckBox checked={open} disabled={busy} onChange={setOpen}>Open it</CheckBox>
          <div className="spacer" />
          {busy && desktop ? (
            <>
              {!launching && <Button variant="ghost" tip="A package install already in progress can finish" onClick={() => { abort.current?.abort(); dismiss(); }}>Cancel</Button>}
              <Button ref={backgroundButton} onClick={dismiss}>Run in background</Button>
            </>
          ) : (
            <>
              <Button variant="ghost" ref={backgroundButton} onClick={dismiss}>{busy ? "Run in background" : "Cancel"}</Button>
              <Button variant="primary" busy={busy} disabled={blocked} onClick={() => void submit()}>
                {desktop && environment && !environment.installed && !environment.unavailableReason ? "Install and create" : "Create"}
              </Button>
            </>
          )}
        </>
      }
    >
      <Field label="Session type" inline>
        <Segmented<Mode>
          label="Session type"
          value={mode}
          disabled={busy}
          onChange={changeMode}
          options={[
            { value: "terminal", label: <><SquareTerminal size={14} />Terminal</>, tip: "Switch type with Ctrl+T" },
            { value: "desktop", label: <><Monitor size={14} />Desktop</>, tip: "Switch type with Ctrl+T" },
          ]}
        />
      </Field>
      <Field label="Name" hint={auto ? `Leave blank to use ${auto}` : "Leave blank to name it automatically"} error={!busy ? invalid : ""}>
        <Input ref={nameInput} data-autofocus maxLength={desktop ? 128 : 64} disabled={busy} placeholder={desktop ? "desktop-name (or empty for auto)" : "session-name (or empty for auto)"} value={name} onValue={(v) => (setName(v), setProblem(""))} />
      </Field>
      {desktop && isRunning(instance) && (
        <Field label="Desktop environment" action={catalog?.distro && <span className="faint truncate">{catalog.distro}</span>}>
          {checkError ? (
            <div className="row">
              <p className="field-error grow" role="alert">{checkError}</p>
              <Button size="sm" onClick={() => { setRetry(retry + 1); nameInput.current?.focus(); }}>Retry</Button>
            </div>
          ) : !catalog ? (
            <div className="row muted" role="status"><Spinner /> Checking the instance…</div>
          ) : !environment ? (
            <p className="field-error" role="alert">No desktop environments are available on this instance.</p>
          ) : (
            <>
              <Select
                value={environment.id}
                disabled={busy}
                onValue={(id) => (setChoice(id), setProblem(""))}
                options={catalog.environments.map((e) => ({
                  value: e.id,
                  label: e.name + (e.unavailableReason ? " · Unavailable" : e.installed ? " · Installed" : ""),
                }))}
              />
              {!busy && (environment.unavailableReason ? (
                <div className="row">
                  <p className="field-error grow" role="alert">{environment.unavailableReason}</p>
                  {environment.canRequestAccelerator && (
                    <Button size="sm" onClick={() => { onClose(); openFleet(r.fleet, "instances"); }}>Fleet settings</Button>
                  )}
                </div>
              ) : (
                <p className="field-hint row">
                  {environment.installed ? <><CheckCircle2 size={13} /> Starts a separate desktop using the installed packages.</> : <><Download size={13} /> Installs the missing packages in this instance on first use.</>}
                </p>
              ))}
            </>
          )}
        </Field>
      )}
      {!desktop && presets.length > 0 && (
        <Field label="Template">
          <div className="presets" role="radiogroup" aria-label="Template" onKeyDown={radioKeys}>
            <button type="button" role="radio" tabIndex={preset ? -1 : 0} aria-checked={!preset} className={cx("preset", !preset && "is-on")} disabled={busy} onClick={() => (setPreset(""), setProblem(""))}>
              <LayoutThumb layout="" panes={1} />
              <span className="truncate">None</span>
            </button>
            {presets.map((p) => (
              <button key={p.name} type="button" role="radio" tabIndex={preset === p ? 0 : -1} aria-checked={preset === p} className={cx("preset", preset === p && "is-on")} disabled={busy} onClick={() => (setPreset(p.name), setProblem(""))}>
                <LayoutThumb layout={p.layout} panes={p.paneCommands.length} commands={p.paneCommands} />
                <span className="truncate">{p.name}</span>
              </button>
            ))}
          </div>
        </Field>
      )}
      {!isRunning(instance) && <Callout tone="warning">Start the instance before creating a session.</Callout>}
      {step && (
        <div className="session-progress" role="status">
          <div className="row"><Spinner /><span className="selectable">{step}</span></div>
          {desktop && <p className="field-hint">Follow progress in Activity → Jobs.</p>}
        </div>
      )}
      {problem && <div className="selectable" role="alert"><Callout tone="danger">{problem}</Callout></div>}
    </Dialog>
  );
}
