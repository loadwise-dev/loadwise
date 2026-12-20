---
section: Changed
---

On the Go scan engine, a default `loadwise check` no longer runs the performance, reliability and security rules whose findings it would hide (rules labelled evidence has not admitted yet), so it finishes sooner. Shown findings and exit codes are unchanged. The hidden-count line and `contextualFindingCount` then count only the rules that ran; text output adds a note and JSON sets `skippedUnprovenRules: true`. `--all-findings` runs every rule as before, and so do rules set to `"warn"` or `"error"`, `"showUnprovenRules": true`, `--confidence`, `--review`, `--watch`, `--fail-on contract`, baselines, `--report-unused-dismissals`, `loadwise fix` and `loadwise agent triage`. Secret and dependency rules always run, because a factual confirmation shows their findings. The JS engine runs and counts every rule as before.
