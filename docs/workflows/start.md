# Start stages

A **start stage** starts another workflow of the same fleet instead of running
an agent. It hands its inputs to the new run and is done as soon as that run has
started. It needs no agent and no instance.

Use one when a result decides that other work should follow, and that work has a
workflow of its own. For example, a review agent answers `approve` or `reject`:
`reject` finishes the run, and `approve` runs a start stage that starts the
`release` workflow. If you want one run to wait for the work and use its result,
add stages to the same workflow instead.

## Adding one

- **GUI editor:** drag **Start workflow** from the palette, then choose the
  workflow under **Workflow it starts**.
  - Drop it on a decision to add a case that runs it.
  - Drop it on a stage to run it once that stage is done.
  - Drop it on the empty canvas to place it on its own.
  - **Start workflow** is also in the menu that opens when you drop a
    connection on the canvas, and the toolbar's **Start workflow** button adds
    one after the selected stage or on a new case of the selected decision.
- **TUI editor:** **a**, then choose **▶ start a workflow** instead of an agent,
  and then the workflow. **m** changes the workflow. Give it its inputs with
  **c** on the stage whose result it needs, and **i** for the trigger payload.
- **YAML** (`fleet workflow apply`, `fleet_workflow_apply`): a stage with a
  `start` block and no `agent`.

```yaml
name: review
entry_stage: review
stages:
  review:
    agent: reviewer
    inputs: {event: run.trigger_payload}
  start_release:
    start: {workflow: release}
    inputs: {review: stages.review.output, event: run.trigger_payload}
decisions:
  verdict:
    from: review
    field: verdict
    cases:
      approve: {to: start_release}
      reject: {finish: succeeded}
```

- The workflow must be in the fleet when you save. Save `release` before
  `review`. For a cycle, save one of the workflows without its start stage first.
- A workflow may start itself.
- A start stage takes no instructions, message, feedback, routes or way back,
  and nothing decides on its result.

## What the new run gets

The new run's trigger payload is the stage's inputs, as one JSON object. In the
example, the stages of `release` that read `run.trigger_payload` get:

```json
{"event": {"number": 7}, "review": {"verdict": "approve"}}
```

- A start stage reads inputs like any other stage. When it is added from a
  decision or a stage in the GUI, it reads that stage's result, named after the
  stage.
- The input may be at most 1 MiB. This counts the JSON as Fleet stores it, where
  each `<`, `>` and `&` in a string takes 6 bytes (`<` is `\u003c`). Text with
  many of them, such as HTML, reaches the limit sooner.

The start stage's own result says which run it started, so a later stage can
read it:

```json
{"workflow": "release", "run_id": "3f9c1b7a5d2e4860918273af"}
```

## Two separate runs

- The first run does not wait for the run it started, and does not get its
  result. It goes on to its next stages, or ends.
- Stopping one run leaves the other as it is. So does a failure in the new run.
- The new run uses its own workflow's settings, such as
  [where stages run](instances.md) and the memory limit. That limit can make the
  new run wait, but the start stage is done all the same.
- A start stage starts one run each time it is reached. If the daemon restarts
  partway, it finds the run it already started and does not start another. If a
  decision sends the run back and the stage is reached again in a later round,
  it starts another run.

Each run shows the other:

- **GUI:** on the first run's page, the start stage has **Open the run it
  started**. The new run's page says **started by**, with a link back.
- **TUI:** the run history (**H**) shows **▶ started workflow** and the run ID on
  the stage, and **Started by workflow** on the new run.
- **CLI:** `fleet workflow inspect` has the new run's ID in the stage's `output`,
  and the new run has `started_by`.

## When it cannot start

These fail the stage, and the run ends as `failed` with the reason:

- the workflow is no longer in the fleet, or is no longer valid;
- the input is over 1 MiB;
- the new run would be the 11th in a chain, see below.

Any other problem may pass, for example when the daemon cannot read its state or
save the new run. The stage then stays pending, and Fleet tries again every
second until it works or you stop the run. The run's other stages go on. The
reason shows on the stage in the GUI and the TUI, and in `waiting` in
`fleet workflow inspect`.

## Chains and cycles

Workflows may start each other in a cycle: `a` starts `b`, and `b` starts `a`.
Put the start stage on a case of a decision, so that the cycle can end.

At most 10 runs may start each other in a row. The first one is the run that you
or a trigger started. In the 10th, a start stage fails. The limit is not a
setting.

The limit is on the length of a chain, not on the number of runs. A run with
several start stages starts several chains: a workflow that starts itself twice
can reach 1,023 runs. Use only one start stage in a cycle.

## Deleting, exporting and importing

- A workflow that another one starts cannot be deleted. The message names the
  workflow and the stage: change or delete that stage first. A workflow that
  only starts itself can be deleted.
- An [export](import-export.md) has the name of the workflow a stage starts, not
  that workflow. Export it on its own as well.
- An import is refused, with a message that names the workflow, when the fleet
  does not have it. Import that workflow first. For a cycle, import one of the
  workflows without its start stage and add that stage last.
- A workflow that starts itself still does when it is imported under another
  name.
