---
id: migration-breaking-drop
title: migration-breaking-drop
description: "A migration drops a column or table that running code may still use."
checker: reliability
group: "Migration safety"
impact: critical
fixable: inline
related: [migration-breaking-rename]
---

## What it flags

Dropping a column or table that running application code may still use.

For PostgreSQL, the rule also flags `TRUNCATE` on an existing table and `DROP SCHEMA ... CASCADE`. The first removes all rows. The second can also remove dependent objects in other schemas.

In SQLite, a table rebuild that creates a replacement, copies the rows with `INSERT INTO new (a, b) SELECT a, b FROM old`, drops the old table and renames the replacement into place, as Prisma and drizzle-kit generate, is reported as contextual: columns the copy leaves out are discarded, so check the column list. Deferring the drop does not work here, because the rename that follows needs the old table gone.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-breaking-drop`. The migration command does not read `loadwise.config.json`.
