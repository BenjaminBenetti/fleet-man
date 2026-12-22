# Exporting and importing a workflow

A workflow needs more than its graph to run: the agents its stages run and the
triggers that start it. An export writes all three to one file. An import adds
them to a fleet, using what the fleet already has instead of adding copies.

## Export

- **GUI:** a workflow's **⋯** menu in **Automation**, **Export…**; or the
  export button in the workflow editor's toolbar. The editor exports the saved
  workflow, not unsaved edits.
- **CLI:** `fleet workflow export <fleet> <workflow> [-o file]`.

The file holds:

- the workflow, as `fleet workflow show` prints it;
- each agent a stage runs, with its command, system prompt and where it runs.
  Notify and Start workflow stages run no agent. A workflow that a stage
  [starts](start.md) is not in the file, only its name, and the fleet you import
  into must have it already;
- each trigger that starts the workflow, with its type, schedule, webhook,
  filter, script, prompt and whether it is paused. A trigger in the file always
  starts the workflow it comes with, so the file names no target.

```yaml
# Fleet workflow "triage", the agents it runs and the triggers that start it.
# Import it in fleet gui (Automation, Workflows, Import) or with: fleet workflow import <fleet> <file>
kind: fleet-workflow
version: 1
workflow:
  name: triage
  entry_stage: read
  stages:
    read:
      agent: reader
      inputs:
        event: run.trigger_payload
agents:
  - name: reader
    command: claude '${PROMPT}'
    system_prompt: Sort each message into billing, bugs or other.
    backend: devcontainer
triggers:
  - name: nightly
    type: schedule
    prompt: Sort last night's mail.
    cron: 0 2 * * *
```

The editor's canvas layout is kept by the GUI, not the workflow, so the file
does not carry it. Import also takes a bare workflow, as `fleet workflow show`
prints it, with no agents or triggers. `fleet workflow apply` refuses an
export and points to import.

## Import in the GUI

**Import** in the Workflows column of **Automation**, **Import workflow…** in
a fleet's menu, or *fleet*: **import workflow…** in the command palette. Pick
the file and a dialog shows what the import will do. Nothing changes in the
fleet until **Import**, and then everything is added in one change to the
fleet's settings, or nothing is.

### The workflow

It keeps the name in the file. If the fleet has a workflow of that name,
choose another name or **Replace the saved workflow**.

### Agents

Each agent the stages run, with what it runs (**What it runs** shows the
command and system prompt). **Its stages run on** picks the agent:

- one the fleet has with the same command, system prompt and target, under any
  name: it runs the stages, and no copy is added. This is the default;
- otherwise, the fleet's agent of the same name, if it has one. The dialog says
  what differs (its system prompt, say), so you can add the file's instead;
- otherwise, **a new agent**: the file's, added under its name or one you type;
- or **any of your agents**, to run the stages with yours.

The stages are rewritten to run the agent chosen. A bare workflow names
agents without defining them, so each must be one of yours.

### Triggers in the file

Each with its type, schedule or webhook, filter, prompt and script. **Import**
chooses **Add it**, **Add it, paused** or **Leave it out**, and **As** its
name. By default a trigger is added, unless:

- the fleet has the same trigger, firing on the same thing with the same
  prompt. The dialog names it and what it starts; the file's is left out;
- the fleet has another trigger of its name. Add it under another name, or
  leave it out;
- it is a **bash** trigger. Its script runs on the daemon's host, not in an
  instance, so it is added paused. The dialog shows the script and warns while
  a bash trigger is being added. Enable it in Automation once you have read it.

A trigger that would be exactly one the fleet has, already starting this
workflow, is never added again, whatever is chosen. Importing the same file
twice adds nothing the second time.

### Your triggers

Below the file's triggers, **Assign** points one of the fleet's triggers at
the imported workflow, and **New** adds one that starts it: the same as the
editor's [Triggers section](editor-agents-triggers.md#the-workflows-triggers).
They are pending until **Import**, and added with the workflow.

## Import from the CLI

```
fleet workflow import <fleet> <file>       # - reads stdin
  --name name                      import the workflow as name
  --replace                        replace a stored workflow of that name
  --use agent=mine                 use your agent instead of the file's
  --add-agent agent[=name]         add the file's agent[=name]
  --add-trigger trigger[=name]     add trigger[=name]
  --pause-trigger trigger[=name]   add trigger[=name], paused
  --skip-trigger trigger           don't add trigger
  -n, --dry-run                    print what it would do; change nothing
```

Without flags it does what the dialog does by default. Names in the flags are
the file's. It prints a line for what it did with the workflow, each agent and
each trigger:

```
$ fleet workflow import prod triage.fleet-workflow.yaml --use reader=sorter --pause-trigger nightly=nightly-sort
workflow triage: added
agent reader: runs as the fleet's sorter
trigger nightly: added as nightly-sort, paused
```
