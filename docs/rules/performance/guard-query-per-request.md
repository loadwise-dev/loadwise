---
id: guard-query-per-request
title: guard-query-per-request
description: "A guard or per-request hook runs a database query before every handler."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: inline
---

## What it flags

A guard or similar per-request hook runs a database query before every handler.

Queries recognized, each only when the called method is declared by the library: Prisma, TypeORM, Sequelize, Mongoose, Drizzle and node-postgres; MikroORM `find*`, `count` and query builder results on an entity manager, repository or query builder (not the in-memory `Collection.count()`); the MongoDB driver's `findOne`, `countDocuments`, `estimatedDocumentCount` and `distinct`, and `find` or `aggregate` when the cursor is read (`toArray`, `next`, `tryNext`, `hasNext`, `forEach`); mysql2 `query` and `execute`; Kysely `execute`, `executeTakeFirst` and `executeTakeFirstOrThrow`; and Knex or Objection builders, reported at the last call of a chain that is awaited, returned, included in an awaited or returned built-in `Promise.all` or `Promise.allSettled`, or executed by `.then()`. The rule follows direct local callback calls, including known array slots, and the fulfillment callback of `Promise.resolve().then(...)`.

Knex and Objection builders and MongoDB cursors can also be stored in a local constant and copied to other constants. The rule follows later reads in the same block while the handle stays local.

Not checked: postgres.js, whose queries are tagged templates rather than calls; better-sqlite3, which runs in process with no network round trip; and Redis, which is the cache this rule recommends.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Cache the lookup with a short TTL and explicit invalidation, or carry the claims in the token.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "guard-query-per-request": "off" }
}
```
