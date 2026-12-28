---
id: db-duplicate-index
title: db-duplicate-index
description: "A database index is covered by another index on the same table."
checker: performance
group: "Database inspection (optional)"
impact: low
fixable: inline
related: [db-unindexed-foreign-key, db-seq-scan-heavy-table, db-slow-query-plan, db-missing-index, mongo-collection-scan-observed, db-unused-index]
---

## What it flags

A database index is covered by another index on the same table.

This rule is shown by default by `loadwise perf db`, the only command that reports it. The `rules` setting in the Loadwise config does not apply to it: pass `--ignore db-duplicate-index` to leave it out. Lower-confidence findings appear only with `--all-findings`.
