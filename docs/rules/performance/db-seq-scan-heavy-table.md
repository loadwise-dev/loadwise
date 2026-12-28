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

This rule is shown by default by `loadwise perf db`, the only command that reports it. The `rules` setting in the Loadwise config does not apply to it: pass `--ignore db-seq-scan-heavy-table` to leave it out. Lower-confidence findings appear only with `--all-findings`.
