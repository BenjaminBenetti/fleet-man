# PR #336 renderer walkthrough evidence

Production Fleet GUI renderer built from pull request head `2fdaa2505dc19cbc033edfe8d7272837c1b1ffbc` and exercised in an isolated Chromium 158 headless browser. All screenshot state, including the local endpoint and run IDs, is a controlled synthetic WebSocket/host bridge fixture; no real accounts, agents, daemon, containers, or user data were used. These screenshots demonstrate UI interactions and rendering, not proof of live execution.

- 01: Enabled Wait for it to end, then saved and checked the outgoing workflow wait field.
- 02: Selected child workflow's returned tag output, saved, and checked the outgoing return reference.
- 03–04: Parent waiting, click through to the child run and back via parent link.
- 05: Child succeeded; parent shows returned data and status-based decision.
- 06: Child failed; the guarded parent's failure decision and skipped announce stage are rendered.
- 07–08: Pressed Stop and confirmed it; fixture responds with parent and child stopped, and renderer displays both states.

Harness asserted saved workflow data, exact run links, stop call and resulting states; zero uncaught renderer exceptions. The runtime outcomes are simulated by the fixture. Independent Go checks and upstream CI exercise backend behavior.
