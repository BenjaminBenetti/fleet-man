# Fleet workflows in the TUI

For decision nodes that run one of several stages, and instructions per stage,
in the desktop GUI, see [Decisions and stage instructions](decisions.md); for
adding agents and triggers without leaving the GUI editor, see
[Agents and triggers from the workflow editor](editor-agents-triggers.md); for
the instance a run's stages share, see [Where stages run](instances.md); for
stages that send you a desktop notification, see [Notify stages](notify.md);
for stages that start another workflow, see [Start stages](start.md).

The run walkthrough and its keyboard screenshots were captured from Fleet v3.5.0 in tmux. The walkthrough uses an isolated demo fleet with eight named agents. Review brief was created with the visual editor. Canonical digest and Invoice settlement were loaded from their YAML definitions. Each workflow ran deterministic Python agents in real devcontainers. To set up the agents or repeat the runs, follow the example commands. [Runnable examples](../../plan/examples/README.md)

### Connect stages with the mouse

Click **+ Stage** to choose an agent. Click the **[+]** on the stage that produces a result, then click the stage that should receive it. You can also drag from **[+]** onto the receiver. An incoming arrow shows the connection. Under **Receives**, the receiver shows the name it uses to read each result. Fleet supplies a name automatically. Click it to rename it if the agent expects a key such as `submission`.

![Review brief with clickable output ports and the combiner’s decision and three inputs](screenshots/editor-graph.png)

Click **Decision** on a stage to define a rule. **Approve or request changes** sets up both outcomes for `output.decision`, asks which earlier stage should revise the work, and sends that stage the decision agent’s result on rejection. **Finish on a value** and **Loop back on a value** let you specify your own field, case, and outcome. Click **Save** when the graph is ready.

![Decision menu with a review preset, finish rule, and bounded loop rule](screenshots/editor-decision.png)

### Open the editor

On the main Fleet screen, select **workflow-demo** and press **m** to switch from instances to automation.

![Fleet home with workflow-demo selected and the m shortcut in the footer](screenshots/01-main.png)

Under **workflows**, highlight **+ add workflow** with **j/k** and press **Enter**. The other two examples are already saved in this fleet.

![Fleet automation tree with add workflow selected](screenshots/02-automation.png)

Type **Review brief** and press **Enter**. The editor occupies the right pane.

![New workflow name field containing Review brief](screenshots/03-create.png)

### Build the review graph

Press **a**, choose **summarizer**, and name the first stage `summarize`. Fleet binds its `event` input to the trigger payload. Add `code_review`, `test_review`, and `combine` using their corresponding agent definitions.

![Agent definition picker in the visual editor](screenshots/04-add-stage.png)

Select a producer, press **c**, choose the receiving stage, and name its input. Connect `summarize` to both reviewers as `submission`. Give `combine` three inputs named `submission`, `code_review`, and `test_review`. Fleet waits for all three outputs from the same round.

![Connecting the test reviewer output to the named test_review input](screenshots/05-bind.png)

Use **b** on `summarize` to bind the previous submission, both reviews, and the combiner output. Then select `combine` and press **r**. Set the switch field to `output.decision`, match `reject`, and choose `summarize` as the return target. Set the maximum to two returns and the limit outcome to `needs_attention`.

![The bounded return editor with summarize highlighted as its target](screenshots/06-return.png)

Press **f** to map `approve` to `succeeded`, then **s** to save. The combiner publishes a JSON object with a `decision` field. Fleet uses that value to select the route shown below the graph.

![Saved Review brief graph with the combiner inputs and its approve and reject routes](screenshots/07-review.png)

### Start a run and inspect both rounds

Close the graph with **Esc**. Under **triggers**, choose **+ add trigger**, set the type to **Webhook**, use the name `pr` for the endpoint, and filter for `$.action` equal to `opened`. Choose **Review brief** under **Workflows** and save. Reopen the trigger to see its selected target.

![The PR opened webhook trigger with Review brief selected as its target](screenshots/08-trigger-saved.png)

With webhooks enabled in Fleet Settings, send the PR fixture to the trigger’s webhook URL. Select **PR opened** and press **L** to inspect the event. The log links the exact payload to the new run. Press **q** to leave the pager.

Set `FLEET_PR_WEBHOOK_URL` to the URL Fleet displays for this trigger.

```sh
curl --json @plan/examples/inputs/review.json "$FLEET_PR_WEBHOOK_URL"
```

![Trigger event log with the PR 42 payload and its workflow run ID](screenshots/09-webhook-delivery.png)

Reopen **Review brief** and select `summarize` to inspect its previous-round bindings. On revision, the summarizer receives its original event, prior submission, both reviews, and the combiner’s feedback. The saved entry stage shows the four bindings below the graph.

![The summarizer shows its event input and its four previous-round output bindings](screenshots/06b-feedback.png)

Press **H** in the saved graph. Select the run and press **Enter** to inspect it.

![Run history showing the active review run](screenshots/09b-history.png)

While the reviewers start, the inspector lists exactly which named inputs the combiner still needs. Use **r** to refresh.

![Running review inspector showing the combiner waiting for both reviewers](screenshots/09c-active.png)

Use **j/k** to scroll through stage visits. The first combiner rejected commit `abc1234` because eviction could remove pinned entries. Its feedback went back to the summarizer, which submitted `def5678` for another review.

![Round one combiner rejection and the revised submission in round two](screenshots/10-rejected.png)

The same run succeeded after eight stage visits. Its result records `approve`, the revised commit, and the checklist covering pinned entries and passing tests.

![Successful second-round review result with the approved checklist](screenshots/11-approved.png)

### Canonical digest

Open **Canonical digest**. Its single `digest` stage reads the payload under `document` and publishes a SHA-256 digest.

![Canonical digest graph showing one stage bound to the trigger payload](screenshots/12-digest.png)

Start it with the command below, then open **H → Enter** in its editor. The agent hashed 74 bytes of canonical JSON in one visit.

```sh
fleet workflow run workflow-demo 'Canonical digest' --input plan/examples/inputs/digest.json
```

![Successful digest run with the SHA-256 result and byte count](screenshots/13-digest-result.png)

### Invoice settlement

Open **Invoice settlement**. The parser normalizes the line items, the calculator totals them, and the receipt writer reads `stages.total.output` under `settlement`.

![Three-stage invoice graph with the receipt binding selected](screenshots/14-invoice.png)

Start it with the command below and open **H → Enter**. All three visits succeeded and the receipt reads `INV-314159 | USD 51.25 | 3 items`.

```sh
fleet workflow run workflow-demo 'Invoice settlement' --input plan/examples/inputs/invoice.json
```

![Successful invoice inspector showing the USD 51.25 receipt](screenshots/15-invoice-result.png)
