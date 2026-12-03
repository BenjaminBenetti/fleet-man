# Decisions and stage instructions

A **decision** routes a workflow on what an agent answers. It reads one field of
a stage's JSON result and takes exactly one of its **cases**: run a stage, end
the run, or send the run back to an earlier stage a bounded number of times.
The agent that produces the result is told every case: its value, what it means
and what choosing it does.

**Stage instructions** are an optional text on each stage: what the agent should
do at that stage. They belong to the stage, not to the agent, so one reusable
agent can classify at one stage and draft a reply at another, while its own
system prompt stays as it is.

The example below is [`plan/examples/visit-requests.yaml`](../../plan/examples/visit-requests.yaml):
one `coordinator` agent at three stages, and a decision with three cases. The
screenshots show it in the GUI's (`fleet gui`) workflow editor and run view.

## Build it in the GUI

1. Open the command palette (**Ctrl+Shift+P**) and choose **New workflow**, or
   **Workflows → +** in a fleet's automation panel.
2. Click **+ Stage** and choose `coordinator` (or **New agent…** to add it
   without leaving the editor: see
   [Agents and triggers from the workflow editor](editor-agents-triggers.md)).
   In the inspector, name it
   `classify` and write its **Stage instructions**:

   ```text
   Read the visitor's request and decide what should happen with it.
   Book it only when it gives both an address and a date range.
   ```

   **Ctrl+Enter**, or leaving the field, keeps them. The first stage reads the
   trigger payload; rename that input to `request`.
3. Add `schedule_visit` and `ask_for_details` the same way, each with its own
   instructions, and give each the trigger payload as `request` (**Add an
   input… → Trigger payload**).
4. Drag **Decision** from the palette onto `classify`. Or select `classify`
   and click **Decision** in the toolbar (or press **D**), or drag a line from
   `classify`'s right edge onto the empty canvas and choose **Decision on its
   result**. The decision node `next_step` appears right of `classify`. It
   reads the field `next_step` of `classify`'s result and starts with no
   cases: nothing, not even approve/reject, is assumed. Dropped on the empty
   canvas, a decision asks which stage's result it reads: click that stage.
5. Add a case for each value the agent may choose. Click the decision's
   **+ case** and type the value in its row: **Enter** adds it, **Esc** leaves
   it. A new case finishes the run until you drag its port to the stage it
   should run. Or drag **+ case** onto that stage first and type the value
   then. **Add a case** in the inspector opens the same as a form. Each case has
   - a **value**: the exact string the agent writes, any text up to 64 bytes;
   - a **meaning**: when the agent should choose it, in plain words;
   - what happens **then**: *Run a stage*, *Finish the run* with an outcome, or
     *Go back to a stage* at most *N* times, then end the run with an outcome.

   For the example: `book` runs `schedule_visit`, `clarify` runs
   `ask_for_details`, and `archive` finishes the run as succeeded. A case that
   runs a stage gives it the deciding stage's result as an input; this example
   renames it to `triage`.
6. Open **What coordinator is told at classify** at the foot of the inspector
   to see the instructions and decision exactly as the daemon will give them.
7. Optionally, under **Triggers**, **Assign** a trigger of the fleet or add a
   **New** one: they are saved with the workflow.
8. **Save**, name it `Visit requests`.

![The Visit requests graph: classify, the next_step decision with its three cases, and the stage each case runs](screenshots/gui-decision.png)

Keys: **D** adds a decision on the selected stage, **n** a case to the selected
decision, **f** a case that finishes the run, and **r** one that goes back;
each opens the case's row on the decision for its value. For
a review loop, the decision's menu (right-click it) offers **Approve or request
changes…**: `approve` finishes the run and `reject` sends it back to the stage
you choose, with the result as feedback. Nothing adds those two by itself.

To change a case, drag its port to another stage (to an earlier one, or the
deciding stage, it goes back there, with the result as feedback), double-click
its value to rename it, edit it in the inspector, or right-click its edge. **Undo** (Ctrl+Z) covers every edit. The editor refuses
what could not run, and says why: a value used twice, an empty or padded value,
a case that would run a stage before the decision (use *Go back* for that), or
a return without a positive limit. A case whose stage was removed is removed
with it; renaming a stage renames it in every case.

Branches can meet again. A stage that reads the results of several cases'
stages runs after the one taken, with its result; and several decisions, or
several cases of one, may lead to the same stage, which runs when one of them
chooses it.

## Going back every time

Not every loop needs a decision. Draw a line from a stage back to an earlier
stage, or to itself, and it goes back there **every time it is done**, with its
result as feedback (the target gets a `previous.<id>.output` input). For
example, QA's `issues` case runs a `fix` stage that always goes back to
`plan`: the loop ends when QA chooses `pass`, since `fix` then does not run.

A way back has a limit: after `max_returns` returns (3 when drawn), the run
ends as `needs attention`, `failed` or `succeeded`, or **goes on past it** to
the stages that read its result. Change both in the stage's inspector, under
**After it**; right-click the line to remove it. In the TUI, **B** on a stage
sets it, and **x** removes it.

In YAML:

```yaml
stages:
  plan:
    agent: planner
    inputs: {event: run.trigger_payload}
    return_inputs: {fix: previous.fix.output}  # set when fix sent it back
  # build and qa as before; qa's decision runs fix on issues
  fix:
    agent: coder
    inputs: {issues: stages.qa.output}
    back:
      to: plan              # this stage or an earlier one
      max_returns: 3
      on_limit: needs_attention  # or succeeded, failed, continue
```

A stage that goes back every time cannot have a decision, since nothing would
read it. To go back only on some results, decide on its result and make the
way back one of the cases: a line drawn back from a stage that has a decision
adds such a case.

## What happens in a run

- Fleet reads the field from the result the deciding stage publishes. A dotted
  field (`triage.next_step`) reads a nested object. The value must be a JSON
  string equal to one case's value.
- **Exactly one case is taken.** A case that runs a stage starts that stage
  (once its other inputs are there). The stages of the other cases are
  **skipped**: nothing starts for them and nothing waits for them. A stage
  that reads skipped stages' results goes without them, and is skipped too
  only when every stage it reads was (the trigger payload does not count).
- A stage several decisions lead to runs when any one of them chooses it, and
  is skipped when none can any more.
- A stage that goes back every time starts a new round from its target each
  time it is done, with its result as that stage's feedback. After
  `max_returns` returns the run ends with `on_limit`, or with `continue` goes
  on to the stages that read its result.
- A **finish** case ends the run with its outcome (`succeeded`,
  `needs_attention` or `failed`).
- A **return** case starts a new round from its stage, which may be the
  deciding stage itself. The returned stage gets its `previous.<id>.output`
  inputs, for example the deciding stage's result as feedback. After
  `max_returns` returns by that case, the run ends with `on_limit` instead.
- Several decisions can return to one stage, each with its own result as
  feedback. A return hands back what ran in its round: if a first review sends
  the work back, a second review that comes after it has not run, so its
  feedback input is left out. Only feedback that no return could set is an
  error.
- A missing field, a value that is not a string, or a value that is no case
  **fails the run**. No case is taken by default.
- A run that is not ended by a case succeeds when every stage that was not
  skipped has succeeded.
- The run keeps the definition it started with, decisions and instructions
  included. Its history shows each visit's choice, what it led to, and the
  skipped stages; the daemon replays the same choice after a restart.

![A run of Visit requests: classify chose book, schedule_visit ran and ask_for_details was skipped](screenshots/gui-run-decided.png)

## What the agent is told

Each visit launches the stage's agent with its command. The agent's own
**system prompt** (`${SYS_PROMPT}`) is passed apart and is the same at every
stage. The task (`${PROMPT}`) is, in this order:

1. the trigger's prompt;
2. the workflow, stage and round, and where the inputs are and the result goes
   (`$FLEET_WORKFLOW_INPUT`, `$FLEET_WORKFLOW_OUTPUT`);
3. `Instructions for this stage:` and the stage's instructions, when it has
   them;
4. on the stage a decision reads, the decision: the field to set, every value
   with its meaning and what choosing it does, and that a missing or other
   value fails the run;
5. a note that `context.json` holds 3 and 4 as JSON.

For `classify`, parts 3 to 5 read:

```text
Instructions for this stage:
Read the visitor's request and decide what should happen with it.
Book it only when it gives both an address and a date range.

Your result decides what happens next. Set the string field "next_step" of your JSON object to exactly one of these values:
- "archive": Spam, an unsubscribe, or nothing we need to act on.
  If you choose it, the run ends as succeeded.
- "book": The request has an address and a date range we can work with.
  If you choose it, Fleet runs stage schedule_visit next.
- "clarify": The visitor wants a visit, but the address or the dates are missing.
  If you choose it, Fleet runs stage ask_for_details next.
Choose the one value whose meaning fits. Only what that value leads to happens: the stages of the other values do not run. A missing field or any other value fails the run. For example, your result may contain {"next_step":"archive"}.
```

A stage with neither instructions nor a decision gets parts 1 and 2 only, as
before. Stages with the older `switch_on` routes get the same list of values,
without meanings.

### Agent commands that do not take `${PROMPT}`

A custom agent command (for example `python3 stage.py coordinator`) may not read
`${PROMPT}`. Fleet also writes the stage's instructions and decision to
`context.json` beside `input.json`, and gives its path as
`$FLEET_WORKFLOW_CONTEXT`. `input.json` still holds only the named inputs, so a
command that reads it is unchanged.

```json
{
  "workflow": "Visit requests", "stage": "classify", "agent": "coordinator", "round": 1,
  "input": "…/input.json", "output": "…/output.json",
  "instructions": "Read the visitor's request …",
  "decision": {
    "id": "next_step", "field": "next_step",
    "cases": [
      {"value": "archive", "meaning": "Spam, …", "then": "the run ends as succeeded.", "finish": "succeeded"},
      {"value": "book", "meaning": "The request has …", "then": "Fleet runs stage schedule_visit next.", "to": "schedule_visit"}
    ]
  },
  "prompt": "the whole task, as ${PROMPT} has it"
}
```

`plan/examples/demo/stage.py coordinator` reads it: it chooses a value from
`decision.cases` and acts on `instructions`. A command that reads neither
`${PROMPT}` nor `$FLEET_WORKFLOW_CONTEXT` never sees the stage's instructions
or the decision; it still has to write the field, or the run fails.

The whole launch command, prompt included, has to fit tmux's limit of about
15,000 bytes. A visit whose command is longer fails with a message naming what
to shorten. Stage instructions are capped at 8 KiB, a meaning at 1 KiB, and a
decision has at most 16 cases.

## In YAML

`fleet workflow show` and `fleet workflow apply` (and the GUI's **Edit as
YAML**) carry decisions and instructions:

```yaml
stages:
  classify:
    agent: coordinator
    prompt: |
      Read the visitor's request and decide what should happen with it.
    inputs:
      request: run.trigger_payload
  schedule_visit:
    agent: coordinator
    inputs:
      triage: stages.classify.output

decisions:
  next_step:              # its own id: not a stage's
    from: classify        # the stage whose result it reads; one decision per stage
                          # (not one that goes back every time)
    field: next_step      # a name or a dotted path
    cases:
      book:
        meaning: The request has an address and a date range.
        to: schedule_visit          # run a stage
      archive:
        finish: succeeded           # or end the run
      unsure:
        return_to: classify         # or go back: this stage or an earlier one
        max_returns: 2
        on_limit: needs_attention
```

Each case does exactly one of `to`, `finish` or `return_to`.

## Older definitions

Definitions without decisions or instructions load, run and save unchanged.
A stage's own `switch_on` and `routes` (finish or go back on a value) still run
as before, and the GUI still edits them; **Convert to a decision** on such a
stage makes an equal decision node, with forward cases and meanings available.
A stage cannot have both. The TUI shows decisions and stage instructions and
keeps them when it saves; to edit a decision node, use the GUI or YAML.
