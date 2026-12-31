---
id: migration-constraint-not-valid
title: migration-constraint-not-valid
description: "A constraint is added and validated in one step instead of NOT VALID first."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-set-not-null-scan, migration-constraint-without-index]
---

## What it flags

Adding a PostgreSQL `CHECK` or foreign key constraint to an existing table without `NOT VALID`, or validating a constraint in the same transaction that added it `NOT VALID`.

Adding a column whose type is a domain with a `CHECK` or `NOT NULL` constraint is flagged too, because PostgreSQL then checks every existing row under an exclusive lock. The domain must be created in one of the checked migrations.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-constraint-not-valid`. The migration command does not read `loadwise.config.json`.
