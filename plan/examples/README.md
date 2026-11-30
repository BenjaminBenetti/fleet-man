# Running the Fleet workflow examples

Each example uses named Fleet agents. The included Python commands produce deterministic results inside ordinary devcontainers. Run these commands from the repository root with a Fleet binary that includes the workflow command.

```sh
fleet up workflow-demo/seed --repo "file://$PWD/plan/examples/demo"
for agent in summarizer code-reviewer test-reviewer review-combiner checksum invoice-parser invoice-calculator receipt-writer; do
  fleet agent create workflow-demo "$agent" --command "python3 stage.py $agent"
done

fleet workflow apply workflow-demo plan/examples/review-brief.yaml
fleet workflow apply workflow-demo plan/examples/canonical-digest.yaml
fleet workflow apply workflow-demo plan/examples/invoice-settlement.yaml

fleet workflow run workflow-demo 'Review brief' --input plan/examples/inputs/review.json
fleet workflow run workflow-demo 'Canonical digest' --input plan/examples/inputs/digest.json
fleet workflow run workflow-demo 'Invoice settlement' --input plan/examples/inputs/invoice.json
fleet workflow history workflow-demo
```

Each `run` prints a run ID. Use `fleet workflow inspect workflow-demo RUN_ID` to see each visit's inputs, instance, published output, decision, and eventual result. On PR 42, the code reviewer rejects commit `abc1234` because eviction removes pinned entries. The test reviewer reports passing tests. The revised submission `def5678` goes to both reviewers and the combiner publishes an approved checklist. This takes eight visits across two rounds. The digest returns the SHA-256 of the 74-byte canonical JSON document. The invoice returns a receipt for USD 51.25.

## Defining a handoff

`inputs` maps the names the receiving agent reads to either `run.trigger_payload` or a complete `stages.<id>.output`. A stage becomes ready after every binding resolves for this run. Each visit receives an input object at `$FLEET_WORKFLOW_INPUT`. Publish a JSON object of up to 1 MiB by writing a sibling temporary file and atomically renaming it to `$FLEET_WORKFLOW_OUTPUT`. Publication completes the visit and Fleet releases its instance. The daemon retains the inputs and outputs in the run history.

The combiner in **Review brief** publishes `{"decision":"approve"}` or `{"decision":"reject","feedback":[...]}`. Fleet reads `switch_on: output.decision` and selects the exact string case. On a return, the summarizer receives its regular inputs plus its declared `previous.<id>.output` bindings. A third rejection ends this example with `needs_attention`. A missing decision or an unmatched value fails the decision stage. Each worker validates any additional fields its own result contract requires. A workflow with no switch succeeds once every stage has published.

Use `fleet trigger create <fleet> <trigger> --workflow '<name>'` with the usual schedule, bash, or webhook flags to start runs automatically. For visual editing, select a fleet in the TUI, press **m**, and open **workflows**. Press **a** to add an agent stage, **c** to connect its output, **b** to add feedback, **r** to define a bounded return, **f** to add a finish case, and **s** to save. **H** opens the saved workflow's runs.
