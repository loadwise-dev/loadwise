---
id: db-unused-index
title: db-unused-index
description: "A database index has not been scanned since statistics were last reset."
checker: performance
group: "Database inspection (optional)"
impact: low
fixable: inline
related: [db-unindexed-foreign-key, db-seq-scan-heavy-table, db-slow-query-plan, db-missing-index, mongo-collection-scan-observed, db-duplicate-index]
---

## What it flags

A database index has not been scanned since statistics were last reset.

This rule is shown by default by `loadwise perf db`, the only command that reports it. The `rules` setting in the Loadwise config does not apply to it: pass `--ignore db-unused-index` to leave it out. Lower-confidence findings appear only with `--all-findings`.
