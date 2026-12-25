---
id: list-count-per-request
title: list-count-per-request
description: "A list endpoint runs a full count query on every request."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A request handler that pages rows also runs a full count (`count`, `findAndCount`, `countDocuments`, `select count(...)`) and returns the total. Cached and first-page-only counts are skipped; counts filtered by an id column, and counts with the same `where` as a list limited to one page (`take`/`limit`), are marked lower confidence. A serial count then page is `count-then-page-serial` instead.

Counts recognized, each only when its type comes from the library:

- Prisma `count`, TypeORM `count`/`countBy`/`findAndCount`/`getManyAndCount`, Sequelize `count`/`findAndCountAll`, Drizzle `count()`, Mongoose `countDocuments`, and node-postgres `select count(...)` text;
- MikroORM `count` and `findAndCount` on an entity manager or repository (`Collection.count()` counts loaded items in memory and is skipped);
- the MongoDB driver's `countDocuments` with a consumed `find(...).toArray()` list on the same collection;
- Objection `resultSize()`, and `page()` or `range()`, whose `total` is the count;
- Knex `count`/`countDistinct` on a builder without `groupBy`, extra selected columns or a promise callback;
- Kysely `fn.count`/`fn.countAll` selected alone (`select((eb) => eb.fn.countAll().as('total'))`) by a query that ends in `execute`, `executeTakeFirst` or `executeTakeFirstOrThrow`; a count in a subquery is skipped;
- mysql2 `query`/`execute` whose SQL selects only `COUNT(...)` and has no `GROUP BY`. A separate `SELECT` with `LIMIT` on the same table counts as paging when awaited or returned directly or in a built-in `Promise.all` or `Promise.allSettled`.

When a Knex or Kysely count names a literal table, its separate list query must name the same table. The rule also covers an unbounded returned list paired with a separate total.

A MongoDB page can also read a cursor stored in a local constant and copied to another constant before `toArray()` runs in the same block.

For Knex and Kysely the total can be followed when the first row is destructured, as in `const [{ total }] = await knex('users').count('* as total')`. mysql2 resolves to `[rows, fields]`, so use `const [[{ total }]] = await pool.query(...)` to reach the first row’s total.

Not checked: postgres.js, whose queries are tagged templates rather than calls; better-sqlite3, which runs in process with no network round trip; and Redis, which is the cache this rule recommends.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "list-count-per-request": "off" }
}
```
