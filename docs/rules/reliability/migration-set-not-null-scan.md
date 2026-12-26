---
id: migration-set-not-null-scan
title: migration-set-not-null-scan
description: "SET NOT NULL scans the whole table while holding a lock."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-constraint-not-valid, migration-constraint-without-index]
---

## What it flags

A PostgreSQL `SET NOT NULL` that can scan the whole table because no validated `CHECK (... IS NOT NULL)` proves the column has no nulls.

The rule also checks named constraints such as `ALTER TABLE orders ADD CONSTRAINT nn NOT NULL email`. Adding the constraint with `NOT VALID` defers the validation scan.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-set-not-null-scan`. The migration command does not read `loadwise.config.json`.
