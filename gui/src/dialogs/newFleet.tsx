import { TriangleAlert } from "lucide-react";
import { useRef, useState } from "react";
import { errorText } from "../api/client";
import { rpc } from "../api/client";
import { host } from "../api/host";
import { openLocal } from "../dock/open";
import { isTemplate, nameFromRemote } from "../lib/instance";
import { data } from "../store/data";
import { notify, openDialog, select } from "../store/ui";
import { Button, Callout, Field, Input } from "../ui/basic";
import { Dialog, Loading } from "../ui/overlay";
import { newInstance } from "../actions/instances";
import { problemWith } from "./instance";


export function newFleet(): void {
  openDialog((close) => <NewFleetDialog onClose={close} />);
}

/** "file:///a/my%20dir" as the directory it names. */
function templateDir(url: string): string {
  const u = new URL(url);
  if (u.host && u.host !== "localhost") throw new Error(`template path must be absolute: use file:///abs/path (got "${url}")`);
  const dir = decodeURIComponent(u.pathname).replace(/\/+$/, "");
  if (!dir) throw new Error("template path must name a directory, not the filesystem root");
  return dir;
}

function NewFleetDialog({ onClose }: { onClose: () => void }) {
  const [url, setUrl] = useState("");
  const [name, setName] = useState("");
  const [typedName, setTypedName] = useState(false);
  const [step, setStep] = useState<"url" | "inspect" | "missing">("url");
  const [problem, setProblem] = useState("");
  const [nameProblem, setNameProblem] = useState("");
  const alive = useRef(true);
  const u = url.trim();
  const template = isTemplate(u);
  let hint = "";
  if (template) {
    try {
      hint = (templateDir(u).split("/").pop() ?? "").trim().split(/\s+/).join("-");
    } catch {
      hint = "";
    }
  }
  const derived = template ? hint : nameFromRemote(u);
  const fleetName = template && typedName ? name.trim() : derived;
  const agent = data().app?.agent ?? "";

  const close = () => {
    alive.current = false;
    onClose();
  };

  const add = async (thenInstance: boolean) => {
    try {
      const r = await rpc("CreateFleet", { name: fleetName, remote: u });
      for (const w of r.warnings ?? []) notify("warning", `⚠ ${w}`);
      notify("success", `Added fleet ${fleetName}`);
      select({ kind: "fleet", fleet: fleetName });
      close();
      if (thenInstance) setTimeout(() => void newInstance(fleetName), 250);
      return true;
    } catch (e) {
      setStep("url");
      setProblem(`Failed to add fleet: ${errorText(e)}`);
      return false;
    }
  };

  const submit = async () => {
    setProblem("");
    setNameProblem("");
    if (!u) return setProblem("URL cannot be empty");
    if (template) {
      try {
        templateDir(u);
      } catch (e) {
        return setProblem(errorText(e));
      }
      const p = await problemWith("fleetName", fleetName);
      if (p) return setNameProblem(p);
      if (data().state?.fleets[fleetName]) return setNameProblem(`Fleet ${fleetName} already exists`);
    } else if (!fleetName) return setProblem("Could not derive fleet name from URL");
    const existing = data().state?.fleets[fleetName];
    if (existing) return setProblem(existing.remote === u ? `Fleet ${fleetName} already exists` : `Fleet ${fleetName} already exists, with ${existing.remote}`);
    setStep("inspect");
    try {
      const r = await rpc("InspectRepo", { remoteUrl: u, branch: "", detectHomeDir: false }, { timeoutMs: 5 * 60 * 1000 });
      if (!alive.current) return;
      if (r.hasDevcontainer) await add(false);
      else setStep("missing");
    } catch (e) {
      if (!alive.current) return;
      setStep("url");
      setProblem(`Could not inspect repo: ${errorText(e)}`);
    }
  };

  const setup = async () => {
    if (!agent) return notify("error", "No coding agent available: no coding agent found on PATH (tried: claude, codex, gemini, copilot)");
    const remote = u;
    if (await add(false)) {
      notify("info", `Added fleet ${fleetName} — launching setup agent...`);
      openLocal("setup-agent", `Set up ${fleetName}`, remote);
    }
  };

  if (step === "missing") {
    const abort = () => {
      notify("info", "Cancelled — fleet not added");
      close();
    };
    return (
      <Dialog
        key="missing"
        title="No devcontainer.json found"
        subtitle={u}
        icon={<TriangleAlert size={18} />}
        onClose={abort}
        onSubmit={abort}
        footer={
          <>
            <Button variant="ghost" onClick={() => setStep("url")}>Back</Button>
            <div className="spacer" />
            <Button onClick={() => void setup()}>Set it up with {agent || "an agent"}</Button>
            <Button variant="primary" data-autofocus onClick={abort}>Do not add the fleet</Button>
          </>
        }
      >
        <p>{template ? "This template dir" : "This repository"} has no .devcontainer/devcontainer.json. fleet-man needs one before it can provision instances.</p>
        {agent ? (
          <Callout tone="info" title={`Setup agent: ${agent}`}>{template ? "Works in the template dir and walks you through configuration." : "Clones the repo and walks you through configuration."}</Callout>
        ) : (
          <Callout tone="warning" title="No agent found">Install claude, codex, gemini, or copilot to use Setup.</Callout>
        )}
      </Dialog>
    );
  }
  return (
    <Dialog
      key="url"
      title="New fleet"
      subtitle="A repository, and the instances that work on it"
      onClose={() => {
        if (step === "inspect") notify("info", "Cancelled");
        close();
      }}
      onSubmit={() => step === "url" && void submit()}
      footer={
        <>
          <Button variant="ghost" onClick={close}>Cancel</Button>
          <Button variant="primary" busy={step === "inspect"} onClick={() => void submit()}>Add</Button>
        </>
      }
    >
      <Field
        label="Repository"
        hint="A git URL to clone, or file:///abs/dir to copy a local template dir into each instance"
        error={problem}
        action={<Button size="sm" variant="ghost" onClick={() => void host.pick({ directory: true, title: "Template dir" }).then((p) => p[0] && (setUrl(`file://${encodeURI(p[0])}`), setProblem("")))}>Pick a template dir</Button>}
      >
        <Input data-autofocus maxLength={256} placeholder="git@github.com:org/repo.git" value={url} readOnly={step === "inspect"} onValue={(v) => (setUrl(v), setProblem(""))} />
      </Field>
      {template ? (
        <Field label="Name" hint="A local dir has no repo name to derive the fleet name from — pick one" error={nameProblem}>
          <Input maxLength={64} placeholder="fleet-name" value={typedName ? name : derived} readOnly={step === "inspect"} onValue={(v) => (setName(v), setTypedName(true), setNameProblem(""))} />
        </Field>
      ) : (
        derived && <p className="muted">The fleet will be called <b>{derived}</b>.</p>
      )}
      {step === "inspect" && <Loading what={`Inspecting ${u} for devcontainer.json...`} />}
    </Dialog>
  );
}

