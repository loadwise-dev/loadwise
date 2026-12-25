---
section: Changed
---

A default `loadwise check` no longer runs the performance, reliability and security rules whose findings it would hide (rules labelled evidence has not admitted yet), so it finishes sooner. Shown findings and exit codes are unchanged. The hidden-count line and `contextualFindingCount` then count only the rules that ran; text output adds a note and JSON sets `skippedUnprovenRules: true`. `--all-findings` runs every rule as before, and so do rules set to `"warn"` or `"error"`, `"showUnprovenRules": true`, `--confidence`, `--review`, `--fail-on contract`, baselines, report formats other than text, JSON and editor, `--report-unused-dismissals`, `loadwise fix` and `loadwise agent triage`. `check --watch` skips the same rules as a normal check. A plain `loadwise fix` still proposes no fix for a hidden rule. Secret and dependency rules and `stream-pipe-unhandled-error` always run, because some of their findings show by default.
