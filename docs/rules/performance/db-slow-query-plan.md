---
id: db-slow-query-plan
title: db-slow-query-plan
description: "A plan uses full scans or large MySQL filesorts or temporary tables."
checker: performance
group: "Database inspection (optional)"
impact: high
fixable: inline
related: [db-unindexed-foreign-key, db-seq-scan-heavy-table, db-missing-index, mongo-collection-scan-observed, db-unused-index, db-duplicate-index]
---

## What it flags

The checker reports full table scans on large tables when the plan shows a filter.

For MySQL, it also reports filesort and temporary-table operators with an input estimate of at least 10,000 rows, including plans that use an index to read the table. Operators below that threshold or without a usable input estimate stay quiet.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "db-slow-query-plan": "off" }
}
```
