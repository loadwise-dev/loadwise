---
id: db-missing-index
title: db-missing-index
description: "A query plan scans a table that a suggested index would let it seek."
checker: performance
group: "Database inspection (optional)"
impact: high
fixable: inline
related: [db-unindexed-foreign-key, db-seq-scan-heavy-table, db-slow-query-plan, mongo-collection-scan-observed, db-unused-index, db-duplicate-index]
---

## What it flags

A query plan scans a table that a suggested index would let it seek.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "db-missing-index": "off" }
}
```
