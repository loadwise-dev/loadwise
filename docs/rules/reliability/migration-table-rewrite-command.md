---
id: migration-table-rewrite-command
title: migration-table-rewrite-command
description: "A migration runs VACUUM FULL, CLUSTER or REINDEX, which rewrites or locks the table."
checker: reliability
group: "Migration safety"
impact: critical
fixable: inline
related: [migration-column-type-rewrite]
---

## What it flags

A PostgreSQL `VACUUM FULL`, `CLUSTER`, or non-concurrent `REINDEX` that can hold locks for the duration of the operation.

The rule also checks `ALTER TABLE` commands that can copy or rewrite an existing table, including `SET LOGGED`, `SET UNLOGGED`, `SET TABLESPACE` and `SET ACCESS METHOD`. Changing a stored generated column with `SET EXPRESSION` can recompute every row.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-table-rewrite-command`. The migration command does not read `loadwise.config.json`.
