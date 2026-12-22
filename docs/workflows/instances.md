# Where a workflow's stages run

By default a workflow is **single instance**: a run creates one instance and
runs every stage in it. Turn it off to give each stage an instance of its own.

## Single instance (the default)

- When a run starts, Fleet creates one instance for it, named `wf-<run id>`.
  Every stage runs there, in a tmux session of its own named after the stage
  and the round: `review-1`, then `review-2` after a return.
- A stage starts as soon as its inputs are there. Only the run's first stage
  waits for the instance to be created.
- The stages share the instance's workspace, so what one stage writes, the next
  one finds. Stages that run at the same time work in it at the same time.
- When a stage is done, Fleet ends its session. That happens when it published
  its result, when it failed, or when the run went back past it. The instance
  is destroyed when the run ends.
- Each agent has a deploy target, the place its instance is created. Agents
  whose target is another backend or Kubernetes cluster share one instance
  there: `wf-<run id>-t2`, and so on. On a cluster, that instance takes one slot
  under the cluster's limits. The slot counts against the agent whose stage
  created it.
- If the instance is deleted while stages run in it, the run fails. It does not
  start over in a new instance, which would not have the work done so far.

## An instance per stage

Each time a stage runs, it gets an instance of its own, named
`wf-<run id>-<n>`. The instance is destroyed once that stage is done. Stages
never see each other's files, and each one waits for its instance to be
created.

## Setting it

- **GUI editor:** the **Single instance** switch in the toolbar. The same
  switch is in the workflow's pane: click the empty canvas to show it. Like
  other edits, it is saved with **Save** and can be undone.
- **TUI editor:** **I**, or the **[Single instance: on]** button.
- **YAML** (`fleet workflow apply`, `fleet_workflow_apply`): it is on by
  default; `instance_per_stage: true` turns it off.

A run keeps the setting it started with. A change applies to the runs that
start after it is saved. Runs started before Fleet had this setting keep an
instance per stage.

In a run's view, each stage shows its instance and, in a shared instance, its
session. **Terminal** opens that session.

## Memory limit

A workflow can limit the memory its runs use. There is no limit by default.

- While the instances of the workflow's own active runs use more memory than
  the limit, a new run waits to start, and so does a stage that needs a new
  instance. Other workflows' runs and other instances do not count.
- A stage that runs in an instance the run already has, the usual case with
  **Single instance**, is not held back. A Notify or Start workflow stage
  never is.
- Waiting runs and stages go once there is room, the earliest run first.
- Memory is what Fleet last measured of each instance. An instance that is
  still being created, or not measured yet, counts as no room, so waiting
  stages start one at a time.
- Waiting only helps while a stage of a run holding the memory is in progress,
  since only those finish and free it. When none is, for example when a run's
  stage on a second deploy target waits on the run's own first instance, the
  earliest waiting run goes anyway rather than waiting forever.
- A waiting stage has not started: its [stage timeout](#stage-timeout) starts
  when it does.
- The limit applies as it is saved now, so raising or removing it lets waiting
  runs go.
- A waiting run shows **waiting for memory** in the run lists and the
  **Activity** panel, and why in the run's view.

To set it:

- **GUI editor:** **Memory limit (GB)** in the workflow's pane (click the
  empty canvas to show it). Leave it blank for no limit.
- **TUI editor:** **L**, or the **[Memory: no limit]** button. 0 removes it.
- **YAML:** `memory_limit_gb: 8`.

## Stage timeout

Each stage of a run may take 12 hours by default. When a stage runs out of
time, the run fails with `stage deadline exceeded after 12h (the workflow's
stage timeout)`. Its other stages stop, and its instances are destroyed, with
any work in them that was not pushed.

- The time counts from when the stage is ready to go. It includes creating
  the run's instance and any time its agent waits for an answer from you.
- A workflow can set a timeout of its own, from 1 minute to 30 days. It
  applies as it is saved now, so raising it gives stages that are running the
  extra time.
- `FLEET_WORKFLOW_STAGE_TIMEOUT` in the daemon's environment (a duration such
  as `4h`) changes the default for workflows that set none.

To set it:

- **GUI editor:** **Stage timeout** in the workflow's pane (click the empty
  canvas to show it): `12h`, `90m`, `1h30m`, or a number of minutes. Leave it
  blank for the default.
- **TUI editor:** **T**, or the **[Stage timeout: 12h]** button. 0 sets the
  default.
- **YAML:** `stage_timeout_minutes: 240`.

## Stopping a run

A running run can be stopped by hand. Its stages that have not finished are
cancelled, their agents' sessions end, and its instances are destroyed, with
any work in them that was not pushed. The run ends as `stopped`, and its
history keeps what its stages did until then.

- **GUI:** **Stop** at the top of the run.
- **TUI:** in the run's view (**H** in the graph editor, then **Enter** on the
  run), **S** or **[Stop]**, then **S** again to confirm.
- **CLI:** `fleet workflow stop <fleet> <run-id>`.
