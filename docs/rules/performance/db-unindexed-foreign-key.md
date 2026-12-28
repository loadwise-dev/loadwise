---
id: db-unindexed-foreign-key
title: db-unindexed-foreign-key
description: "A foreign key on the live database has no index that leads with its columns."
checker: performance
group: "Database inspection (optional)"
impact: high
fixable: inline
related: [db-seq-scan-heavy-table, db-slow-query-plan, db-missing-index, mongo-collection-scan-observed, db-unused-index, db-duplicate-index]
---

## What it flags

A foreign key on the live database has no index that leads with its columns.

This rule is shown by default by `loadwise perf db`, the only command that reports it. The `rules` setting in the Loadwise config does not apply to it: pass `--ignore db-unindexed-foreign-key` to leave it out. Lower-confidence findings appear only with `--all-findings`.
