---
id: orm-first-materialization
title: orm-first-materialization
description: "An ORM, query builder or driver query loads an unbounded result to read only its first row."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: manual
related: [prisma-first-materialization, pg-first-materialization, orm-count-materialization]
---

## What it flags

A list read with no limit whose result is used only for its first row, as `(await query)[0]` or `const [row] = await query`. The database still sends, and the library still builds, every matching row.

Covered list reads, each recognised from the library's types:

- TypeORM `Repository.find()` and `findBy()`;
- Sequelize `Model.findAll()`;
- Mongoose `Model.find()`, also through `lean()`, `sort()`, `select()`, `populate()` and `exec()`;
- MikroORM `find()` and `findAll()` on an entity manager or repository;
- MongoDB `collection.find().toArray()`, also through `sort()` and `project()`;
- Knex `knex('table')` and `knex.select().from('table')` chains;
- Kysely `selectFrom(...).execute()`;
- Drizzle `db.select().from(table)`;
- Objection `Model.query()` chains;
- better-sqlite3 `statement.all()`.

The query must be a plain filter and order: a limit, offset, grouping, distinct or an option the rule does not know keeps it quiet. It recognizes plain column names in Knex, Kysely, Objection and Sequelize projections. A projected expression that can aggregate rows, including an opaque Drizzle selection, keeps the rule quiet. The rule skips filters that pin a conventional key name (`id` or `_id`) or a column declared primary or unique with TypeORM, MikroORM or sequelize-typescript decorators. Actual uniqueness depends on the model or database schema. Unreadable filters, such as a variable or callback, are also skipped. For better-sqlite3, the `prepare(sql)` call must be inline or a `const` binding with a literal `SELECT`. The rule skips a statically recognizable nonnegative outer `LIMIT` (parameterized limits such as `LIMIT ?` can still produce findings). Comments, quoted text, and nested queries do not establish an outer bound.

For Knex and Objection, a simple `orWhere()` branch can match additional rows even when another branch pins a key. The rule stays quiet if every readable branch pins a key, unless the branches are single equalities on the same key with distinct integer values (such as `where('id', 1).orWhere('id', 2)` or `where('id', 1n).orWhere('id', 2n)`). It also stays quiet when the alternate predicate is a callback it cannot inspect, or when a `whereNull()` or `whereNotNull()` test may constrain the key those branches compare; a `whereNull()` or `whereNotNull()` predicate contributes a branch condition without pinning a key, and on another column still leaves the read reported.

For MongoDB and Mongoose, a whole-value `_id` comparison or an explicit `$eq` can pin the identity. An ordinary `id` field, a range, a regular expression, or membership in a list with multiple values can still match several documents. String values that differ only in case or diacritics do not count as distinct identities, because a collection can inherit a default collation that the query does not name.

For a readable TypeORM entity, first-row advice uses its declared primary and unconditional unique keys. Each field in a composite key needs a single equality. A column named `id` alone or a partial key can still match several rows. A unique index with `synchronize: false`, a computed `unique` or `primary` flag, an entity whose base class cannot be read, and a nested criterion on a relation are not proof of one row, so the rule stays quiet there.

Prisma and pg have their own rules, [`prisma-first-materialization`](prisma-first-materialization.md) and [`pg-first-materialization`](pg-first-materialization.md); postgres.js tagged queries are reported by the pg rule.

Not covered: mysql2, whose `[rows, fields]` result reaches the read through a destructured variable these rules do not follow, and Kysely `executeTakeFirst()` without `.limit(1)`, which this rule does not inspect.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Ask the database for one row:

- For TypeORM `find()`, keep the existing options, add `take: 1`, and continue reading the first array element. SQL Server requires an `order` when using `take`. For `findBy()`, consider `findOneBy(where)` with the same filter. Handle its `null` result when no row matches.
- For Sequelize, Mongoose and MongoDB, use `findOne()` and keep the existing filter, ordering and projection. Retain Sequelize `include` and `raw: true` where present. Keep Mongoose `populate()` or `lean()`. The query returns `null` for an empty result.
- For MikroORM, set `limit: 1` on the existing `find()` or `findAll()` options. Preserve the filter, ordering, selected fields and population.
- Knex: `.first()`, which adds `LIMIT 1`.
- Kysely: `.limit(1).executeTakeFirst()`; `executeTakeFirst()` alone adds no `LIMIT`.
- Drizzle: `.limit(1)`.
- Objection: `.limit(1).first()`; `first()` adds no `LIMIT` unless the model sets `useLimitInFirst`.
- better-sqlite3: `.get()`, which steps to the first row only.

Keep a deterministic order when the chosen row matters.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-first-materialization": "off" }
}
```
