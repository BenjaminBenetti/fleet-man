# Notify stages

A **notify stage** tells you something instead of running an agent. When a run
reaches it, Fleet shows a desktop notification, counts it on the GUI's bell, and
keeps it with the run. It needs no agent and no instance, so it is done as soon
as it runs. To start another workflow instead, see [Start stages](start.md).

The usual place for one is a case of a decision. For example, a review agent
answers `approve` or `needs_human`: `approve` finishes the run, and
`needs_human` runs a notify stage that tells you.

## Adding one

- **GUI editor:** drag **Notify** from the palette.
  - Drop it on a decision to add a case that runs it.
  - Drop it on a stage to have it notify once that stage is done.
  - Drop it on the empty canvas to place it on its own.
  - **Notify me** is also in the menu that opens when you drop a connection on
    the canvas, and the toolbar's **Notify** button adds one after the
    selected stage or on a new case of the selected decision.
- **TUI editor:** **a**, then choose **✉ notify** instead of an agent. **m**
  edits the message.
- **YAML** (`fleet workflow apply`, `fleet_workflow_apply`): a stage with a
  `notify` block and no `agent`.

```yaml
name: review
entry_stage: review
stages:
  review:
    agent: reviewer
    inputs: {event: run.trigger_payload}
  tell_me:
    notify:
      message: "PR {{event.number}} needs you: {{review.summary}}"
    inputs: {review: stages.review.output, event: run.trigger_payload}
decisions:
  verdict:
    from: review
    field: verdict
    cases:
      approve: {finish: succeeded}
      needs_human: {to: tell_me}
```

`notify: {}` says only that the run reached the stage.

## The message

- `{{name}}` stands for the stage's input `name`. `{{name.a.b}}` stands for a
  field in it, and a number indexes a list: `{{review.files.0}}`.
- A string goes in as it is, and any other value as JSON. A field that is not
  there leaves nothing.
- A name that is not one of the stage's inputs is refused when the workflow is
  saved. Renaming an input in the GUI renames it in the message.
- A notify stage reads inputs like any other stage. When it is added from a
  decision or a stage in the GUI, it reads that stage's result, named after the
  stage.
- The notification's title is the workflow's name.

A notify stage takes no instructions, feedback or routes, and nothing decides
on its result. Its result is what it said, `{"message": "…"}`, so a later stage
can read it.

## Where notifications show

- **Desktop:** the GUI shows each new notification as a desktop notification,
  the same kind as an agent waiting for you. Clicking it opens the run.
  **Settings → Notify about workflows** turns these off; the bell still counts
  them.
- **The bell:** the title bar's bell shows how many notifications you have not
  read. Clicking it opens **Activity → Workflow Runs**.
- **Workflow Runs:** a run that notified has a bell with its count, lit while
  one of its notifications is unread. Opening the run marks them read, and
  **Mark all read** marks them all.
- **The run:** its page lists what each notify stage said, with the time and
  the stage, above the stages. In the TUI's run history (**H**) they are under
  **Notifications**, and `fleet workflow inspect` has them in `notifications`.

The daemon keeps every run's notifications in its journal, and sends the latest
100 to the apps that watch it. An app that was closed when a notification
fired counts it as unread when it starts, without a desktop notification.

## When Claude asks a question

When Claude Code opens its built-in `AskUserQuestion` prompt, **Question**
appears in blue on the instance row. In a workflow, the run and the asking
stage on its graph also show **Waiting for user**. Choose **Answer in
terminal** on that stage or in the run's notification history to open the
pane where Claude asked. This works when parallel stages share an instance.
The question and your answer stay in that terminal. Other agents keep their
usual working and idle indicators until they have a supported question source.

Each question gets one workflow notification. **Settings → Notify about
workflows** controls its desktop alert. The bell and run history also work
with desktop alerts turned off. Answering the question, cancelling it, or
ending the session clears the live indicator. The history entry remains,
and clicking an expired desktop alert opens the run. A question in a
standalone instance appears on its row.

When reopening a saved question terminal, Fleet verifies the visit, session
and pane again. An older saved panel that lacks the visit information opens
the run, where you can select the current question.

Some Claude Code versions give Fleet no immediate event for an Escape
cancellation. In that case the indicator clears when Claude reports the
end of the turn, receives another prompt, or exits. If the daemon was
offline, each visit can replay its latest 128 question episodes. Entries
already in the run journal remain in its history.

Fleet installs the hooks in the instance user's Claude settings during
provisioning. Existing supported instances receive the update through Fleet's
normal hook repair. A running Claude session may need to be restarted to
load the updated hooks. Older daemons and hooks continue to report their
usual working and idle states.
