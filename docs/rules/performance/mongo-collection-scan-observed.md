---
id: mongo-collection-scan-observed
title: mongo-collection-scan-observed
description: "Profiled MongoDB operations scanned a whole collection."
checker: performance
group: "Database inspection (optional)"
impact: high
fixable: manual
related: [db-unindexed-foreign-key, db-seq-scan-heavy-table, db-slow-query-plan, db-missing-index, db-unused-index, db-duplicate-index]
---

## What it flags

Profiled MongoDB operations scanned a whole collection.

This rule is shown by default by `loadwise perf db`, the only command that reports it. The `rules` setting in the Loadwise config does not apply to it: pass `--ignore mongo-collection-scan-observed` to leave it out. Lower-confidence findings appear only with `--all-findings`.
