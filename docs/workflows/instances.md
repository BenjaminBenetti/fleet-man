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
