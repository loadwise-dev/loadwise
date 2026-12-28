---
id: migration-index-not-concurrent
title: migration-index-not-concurrent
description: "A PostgreSQL index is built without CONCURRENTLY, blocking writes to the table."
checker: reliability
group: "Migration safety"
impact: critical
fixable: inline
related: [migration-concurrent-in-transaction]
---

## What it flags

Building or dropping a PostgreSQL index without `CONCURRENTLY` when the operation can block access to an existing table.

With [Prisma 8](/guides/prisma-typeorm-drizzle#schema-checks), moving a concurrent build into a single-statement migration still puts it inside a transaction. Plan the concurrent build outside Prisma, verify the result and reconcile the migration plan before applying it.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-index-not-concurrent`. The migration command does not read `loadwise.config.json`.
