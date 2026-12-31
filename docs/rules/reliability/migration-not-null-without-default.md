---
id: migration-not-null-without-default
title: migration-not-null-without-default
description: "A NOT NULL column is added without a default, which fails once rows exist."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-volatile-default]
---

## What it flags

Adding a `NOT NULL` column without a default. PostgreSQL can reject the change when the table has rows, and MySQL can reject inserts from older application versions in strict mode.

A PostgreSQL column whose type is a `NOT NULL` domain counts as `NOT NULL`, unless the column or the domain has a default. The domain must be created in one of the checked migrations.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-not-null-without-default`. The migration command does not read `loadwise.config.json`.
