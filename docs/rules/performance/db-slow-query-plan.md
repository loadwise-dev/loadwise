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

This rule is shown by default by `loadwise perf db`, the only command that reports it. The `rules` setting in the Loadwise config does not apply to it: pass `--ignore db-slow-query-plan` to leave it out. Lower-confidence findings appear only with `--all-findings`.
