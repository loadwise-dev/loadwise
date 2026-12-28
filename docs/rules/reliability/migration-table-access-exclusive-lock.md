---
id: migration-table-access-exclusive-lock
title: migration-table-access-exclusive-lock
description: "LOCK TABLE takes an ACCESS EXCLUSIVE lock on an existing PostgreSQL table."
checker: reliability
group: "Migration safety"
impact: high
fixable: manual
related: [migration-missing-lock-timeout]
---

## What it flags

`LOCK TABLE` requests `ACCESS EXCLUSIVE` on an existing PostgreSQL table. Omitting the mode also requests this lock. Once acquired, it blocks reads and writes until the transaction releases it. [PostgreSQL LOCK documentation](https://www.postgresql.org/docs/17/sql-lock.html)

## How to review or fix

Check what the migration needs to protect. Use a weaker mode if it provides the required protection, or schedule the operation and minimize the work performed while holding the lock.

This rule also checks `DETACH PARTITION` and `REFRESH MATERIALIZED VIEW` without `CONCURRENTLY` on existing objects. Check whether the partition layout allows a concurrent detach outside the transaction. For a concurrent refresh, check that the view is populated and has a suitable unique index.
