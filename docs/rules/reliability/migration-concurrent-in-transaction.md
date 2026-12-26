---
id: migration-concurrent-in-transaction
title: migration-concurrent-in-transaction
description: "A CONCURRENTLY index statement runs inside a transaction, where PostgreSQL rejects it."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-index-not-concurrent]
---

## What it flags

A PostgreSQL `CREATE INDEX CONCURRENTLY`, `DROP INDEX CONCURRENTLY`, or `REINDEX ... CONCURRENTLY` inside a transaction.

[Prisma 8](/guides/prisma-typeorm-drizzle#schema-checks) wraps even a single migration statement in a transaction. Run a concurrent index operation separately, verify the result and reconcile the plan so the migration does not repeat the operation.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-concurrent-in-transaction`. The migration command does not read `loadwise.config.json`.
