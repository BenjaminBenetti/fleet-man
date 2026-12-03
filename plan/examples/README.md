# Running the Fleet workflow examples

Each example uses named Fleet agents. The included Python commands produce deterministic results inside ordinary devcontainers. Run these commands from the repository root with a Fleet binary that includes the workflow command.

```sh
fleet up workflow-demo/seed --repo "file://$PWD/plan/examples/demo"
for agent in summarizer code-reviewer test-reviewer review-combiner checksum invoice-parser invoice-calculator receipt-writer; do
  fleet agent create workflow-demo "$agent" --command "python3 stage.py $agent"
done

fleet agent create workflow-demo coordinator --command "python3 stage.py coordinator"

fleet workflow apply workflow-demo plan/examples/review-brief.yaml
fleet workflow apply workflow-demo plan/examples/visit-requests.yaml
fleet workflow apply workflow-demo plan/examples/canonical-digest.yaml
fleet workflow apply workflow-demo plan/examples/invoice-settlement.yaml

fleet workflow run workflow-demo 'Review brief' --input plan/examples/inputs/review.json
fleet workflow run workflow-demo 'Canonical digest' --input plan/examples/inputs/digest.json
fleet workflow run workflow-demo 'Invoice settlement' --input plan/examples/inputs/invoice.json
for request in book clarify archive; do
  fleet workflow run workflow-demo 'Visit requests' --input "plan/examples/inputs/visit-$request.json"
done
fleet workflow history workflow-demo
```

Each `run` prints a run ID. Use `fleet workflow inspect workflow-demo RUN_ID` to see each visit's inputs, instance, published output, decision, and eventual result. On PR 42, the code reviewer rejects commit `abc1234` because eviction removes pinned entries. The test reviewer reports passing tests. The revised submission `def5678` goes to both reviewers and the combiner publishes an approved checklist. This takes eight visits across two rounds. The digest returns the SHA-256 of the 74-byte canonical JSON document. The invoice returns a receipt for USD 51.25.

**Visit requests** routes on an agent's answer instead of a review. One `coordinator` agent runs three stages, each with its own `prompt` (the stage's instructions). The decision `next_step` reads `classify`'s result: `book` runs only `schedule_visit`, `clarify` runs only `ask_for_details`, and `archive` ends the run as succeeded. The three inputs take one path each. The coordinator command does not read `${PROMPT}`: it finds the stage's instructions and the decision's cases in `$FLEET_WORKFLOW_CONTEXT`. See [Decisions and stage instructions](../../docs/workflows/decisions.md).

## Defining a handoff

`inputs` maps the names the receiving agent reads to either `run.trigger_payload` or a complete `stages.<id>.output`. A stage becomes ready after every binding resolves for this run. Each visit receives an input object at `$FLEET_WORKFLOW_INPUT`. Publish a JSON object of up to 1 MiB by writing a sibling temporary file and atomically renaming it to `$FLEET_WORKFLOW_OUTPUT`. Publication completes the visit and Fleet ends its session, or destroys its instance when the workflow gives each stage one ([where stages run](../../docs/workflows/instances.md)). The daemon retains the inputs and outputs in the run history.

The combiner in **Review brief** publishes `{"decision":"approve"}` or `{"decision":"reject","feedback":[...]}`. Fleet reads `switch_on: output.decision` and selects the exact string case. On a return, the summarizer receives its regular inputs plus its declared `previous.<id>.output` bindings. A third rejection ends this example with `needs_attention`. A missing decision or an unmatched value fails the decision stage. Each worker validates any additional fields its own result contract requires. A workflow with no switch succeeds once every stage has published.

Use `fleet trigger create <fleet> <trigger> --workflow '<name>'` with the usual schedule, bash, or webhook flags to start runs automatically. For visual editing, select a fleet, press **m**, and open **workflows**. Click **+ Stage** to add an agent. Click a stage’s **[+]** and then its destination, or drag from **[+]** onto the destination. Fleet connects them immediately. The receiving stage’s **Receives** list shows the input names. Click a name to change it if the agent expects a specific key. For example, the code reviewer in Review brief reads the summarizer’s result as `submission`.

Select the combiner, click **Decision → Approve or request changes**, choose the stage that should revise the submission, and accept or change the return limit. This creates the `approve` and `reject` cases and sends the combiner’s result back on rejection. To reproduce Review brief, rename that feedback input to `review`. Use **Stage actions → Receive a previous round’s result** on the summarizer to include the prior submission and both reviews under the names in the example YAML. Use **Save** to persist the graph. The keyboard also supports **a** to add a stage, **c** to connect, **D** for decisions, **M** for stage actions, **s** to save, and **H** to inspect runs.
