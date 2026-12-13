---
section: Fixed
---

- `loadwise check` lists every selected checker that produced no report in `_coverage` as `{ "status": "incomplete", "reason": "no-source-config" }` when the project has no tsconfig or jsconfig, and the Markdown, HTML, JUnit, Checkstyle, SARIF and GitHub outputs say "Checker report unavailable: no source configuration" for it. A skipped checker does not change the exit code; unreadable checker output still exits 2. `not-applicable` stays reserved for accessibility with `no-frontend-sources`. `loadwise agent verify` records such a checker as unavailable.
