---
id: migration-constraint-without-index
title: migration-constraint-without-index
description: "A unique or primary key constraint builds its index while blocking writes."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-set-not-null-scan, migration-constraint-not-valid]
---

## What it flags

Adding a PostgreSQL `UNIQUE` or `PRIMARY KEY` constraint to an existing table without attaching an existing index with `USING INDEX`. The index build blocks reads and writes. This includes an inline `ADD COLUMN ... UNIQUE` constraint.

Adding an `EXCLUDE` constraint also builds an index and can block reads and writes. PostgreSQL cannot attach a prebuilt index to that constraint with `USING INDEX`. Schedule the build for a maintenance window.

For an inline constraint, add the column without `UNIQUE` first. Review a separate concurrent unique index build outside a transaction, then attach the index where PostgreSQL supports it. The staged change needs manual review.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-constraint-without-index`. The migration command does not read `loadwise.config.json`.
