---
id: db-seq-scan-heavy-table
title: db-seq-scan-heavy-table
description: "A large table is read by many sequential scans on the live database."
checker: performance
group: "Database inspection (optional)"
impact: high
fixable: manual
related: [db-unindexed-foreign-key, db-slow-query-plan, db-missing-index, mongo-collection-scan-observed, db-unused-index, db-duplicate-index]
---

## What it flags

A large table is read by many sequential scans on the live database.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "db-seq-scan-heavy-table": "off" }
}
```
