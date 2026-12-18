---
id: find-then-create-race
title: find-then-create-race
description: "A lookup by key is followed by an insert with that key, with no unique constraint to stop duplicates."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A lookup by one key is followed in the same function, behind a check on its result, by an insert with the same key, and the schema shows no unique constraint on it. Covered shapes:

- Prisma `findFirst`/`findUnique` then `create`; TypeORM `findOne`/`findOneBy` then `save`/`insert`.
- Sequelize `findOne({ where })` then `create`.
- Mongoose `findOne`/`exists` (also with `.lean()`) then `create`; MongoDB driver `findOne` then `insertOne`.
- MikroORM `em.findOne(Entity, where)` then `em.create` + `flush` or `em.insert`, and the same calls on a repository.
- Knex `knex(table).where(...).first()` and Objection `Model.query().findOne(...)` or `.where(...).first()` then `insert`; Kysely `selectFrom(table).where(col, '=', v).executeTakeFirst()` then `insertInto(table).values(...)`.
- Redis (ioredis and node-redis) `get(key)` or `exists(key)` then `set(key, marker)` without `NX`.

Unique keys come from the Prisma schema, TypeORM, Sequelize and MikroORM entities, Mongoose schemas (`unique: true`, `schema.index(..., { unique: true })`) and, for TypeORM, Knex, Kysely and Objection, SQL migrations in the project. Knex, Kysely and Objection have no model to read, so their findings are contextual unless a migration settles the key. MongoDB driver findings are always contextual, because its indexes are created at runtime.

Redis findings need the same key expression on both calls and a fixed marker value (`'1'`, `'locked'`): a computed value is usually a cache fill, where a second writer does no harm.

Not covered: Drizzle (see `drizzle-write-preflight`), node-postgres, postgres.js and mysql2 raw SQL (the key would have to be parsed out of the query text), and better-sqlite3 (synchronous, so a read and a write cannot interleave in one process).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add the constraint and catch the violation (Prisma P2002, Postgres 23505, MySQL `ER_DUP_ENTRY`, MongoDB 11000, Sequelize `UniqueConstraintError`, MikroORM `UniqueConstraintViolationException`), or write it in one statement: `upsert` / `ON CONFLICT`, Sequelize `findOrCreate`, MongoDB `findOneAndUpdate(filter, { $setOnInsert }, { upsert: true })` backed by a unique index on the filter fields (without one, concurrent upserts can still insert duplicates), MikroORM `em.upsert`, Knex and Objection `.onConflict().ignore()`/`.merge()`, Kysely `.onConflict(...)`. For Redis, use `set(key, value, 'NX')` (ioredis) or `set(key, value, { NX: true })` (node-redis).

Without a readable schema the finding is contextual; serializable transactions, locks (`forUpdate`, a Sequelize `lock` option, MikroORM `LockMode.PESSIMISTIC_*`), a Redis `WATCH`, handled duplicates and inserts that already carry a conflict clause are skipped.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "find-then-create-race": "off" }
}
```
