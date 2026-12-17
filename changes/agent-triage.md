---
section: Added
---

- `loadwise agent triage` lists the findings of all five checkers that need project context to judge, with `--include-review-first` for the rules hidden by default. Each item has its code excerpt and a checklist of when the finding is worth acting on and when it is not. The JSON report can be passed straight to `loadwise agent verify`.
- False-positive and intentional outcomes saved with `loadwise agent verify --save` are remembered. The same finding on the same unchanged line becomes contextual with the reason "Reviewed by an agent: <evidence>", and any edit to the line brings it back. `loadwise agent forget [--rule <id>] [--file <path>]` clears remembered verdicts.
- The agent instructions written by `loadwise agent init` now run `agent triage` for performance and reliability findings and record the outcomes with `agent verify --save`.
