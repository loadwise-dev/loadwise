---
id: db-sqlite-large-scan
title: db-sqlite-large-scan
description: "A filtered SQLite query plans an unindexed scan of a large table."
checker: performance
group: "Database inspection (optional)"
impact: medium
fixable: manual
---

## What it flags

`perf db --engine sqlite` reports a simple filtered SELECT when SQLite's query plan identifies an unindexed scan of an unaliased ordinary table with more than 1,000 rows. The command checks at most 1,001 rows per table, and the query plan does not measure how many rows the SELECT would read.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review

Consider whether the filter could use an index. Some scans are deliberate and faster than an index lookup. Compare the query plans before and after any index change. Unknown plan details, aliases that do not resolve to tables, and virtual tables are outside this rule's scope.

Pass `--ignore db-sqlite-large-scan` to omit the rule.
