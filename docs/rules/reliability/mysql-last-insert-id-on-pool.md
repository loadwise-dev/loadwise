---
id: mysql-last-insert-id-on-pool
title: mysql-last-insert-id-on-pool
description: "SELECT LAST_INSERT_ID() runs on a pool, so it can read the ID from another connection than the INSERT."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

An awaited INSERT followed, in the next statement, by `SELECT LAST_INSERT_ID()` on the same connection pool. MySQL keeps the last generated ID per connection, and a pool can run the two queries on different connections, so under load the lookup returns another request's ID or `0`. The rule also checks lookups on a mysql2 pool held in the same local `const` binding inside an INSERT callback, including an inline options object with a readable `sql` property and local `const` aliases of the INSERT statement in callback and awaited queries. It recognizes destructured pool bindings and overloads with named callback types or callable query properties. The rule follows immediately invoked functions and inline or single-use local callbacks from queries on the same pool.

Covered handles:

- mysql2: a promise `Pool` (`createPool` from `mysql2/promise`, or `pool.promise()`), or a callback `Pool` from `mysql2`, with `pool.query(...)` or `pool.execute(...)`.
- Knex: a `Knex` instance, with `knex(table).insert(row)` or `knex.raw('INSERT ...')`, then `knex.raw('SELECT LAST_INSERT_ID()')`.
- Kysely: a `Kysely` instance, with `db.insertInto(table).values(row).execute()`, then ``sql`SELECT LAST_INSERT_ID()`.execute(db)``.

A transaction (`Knex.Transaction`, Kysely `Transaction`), a checked-out mysql2 `PoolConnection` and a single mysql2 `Connection` hold one connection, so they are not reported. Neither is a handle received as a function parameter or a const alias of that handle: a callback such as Kysely's `db.connection().execute(async (db) => ...)` is bound to one connection, and a helper typed `Knex` or `Kysely` is often passed a transaction. Drizzle's mysql2 lookup is covered by [`drizzle-last-insert-id`](../performance/drizzle-last-insert-id.md).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Read the ID from the INSERT result instead of a second query:

- mysql2: read `result.insertId` from the awaited result tuple or the INSERT callback's result argument.
- Knex on MySQL: `const [id] = await knex(table).insert(row)`.
- Kysely: `const { insertId } = await db.insertInto(table).values(row).executeTakeFirstOrThrow()`.

## Not covered

- Prisma, TypeORM, Sequelize, MikroORM and Objection return the generated key from the insert.
- better-sqlite3 has one connection, so `last_insert_rowid()` is not a correctness bug there.
- mysql2 lookups in a separately defined callback, and promise lookups separated from the INSERT by other statements.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mysql-last-insert-id-on-pool": "off" }
}
```
