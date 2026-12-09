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
- MikroORM `em.find()` and `repository.find()`;
- MongoDB `collection.find().toArray()`, also through `sort()` and `project()`;
- Knex `knex('table')` and `knex.select().from('table')` chains;
- Kysely `selectFrom(...).execute()`;
- Drizzle `db.select().from(table)`;
- Objection `Model.query()` chains;
- better-sqlite3 `statement.all()`.

The query must be a plain filter and order: a limit, offset, grouping, distinct or an option the rule does not know keeps it quiet. A Knex, Kysely, Drizzle or Objection query that selects explicit columns, or a Sequelize query with `attributes`, is skipped too, since the selection may be an aggregate that returns one row. A filter that pins a key (`id`, `_id`, or a column declared primary or unique with TypeORM, MikroORM or sequelize-typescript decorators) already returns one row, so it is skipped, and so is a filter the rule cannot read (a variable or a callback). For better-sqlite3, the `prepare(sql)` call must be inline or a `const` binding with literal SQL; a statement with a `LIMIT` or `id =` equality, or whose SQL is not visible, is skipped.

For Knex and Objection, a simple `orWhere()` branch can match additional rows even when another branch pins a key. The rule stays quiet if every readable branch pins a key, unless the branches are single equalities on the same key with distinct integer values. It also stays quiet when the alternate predicate is a callback it cannot inspect, or when a `whereNull()` or `whereNotNull()` test may constrain the key those branches compare.

Prisma and pg have their own rules, [`prisma-first-materialization`](prisma-first-materialization.md) and [`pg-first-materialization`](pg-first-materialization.md); postgres.js tagged queries are reported by the pg rule.

Not covered: mysql2, whose `[rows, fields]` result reaches the read through a destructured variable these rules do not follow, and Kysely `executeTakeFirst()` without `.limit(1)`, which this rule does not inspect.

The exception applies when each alternate branch is one equality on the same key, such as `where('id', 1).orWhere('id', 2)` or `where('id', 1n).orWhere('id', 2n)`; a `whereNull()` or `whereNotNull()` test on another column still leaves the read reported.

## How to review or fix

Ask the database for one row:

- For TypeORM `find()`, use `findOne()` and retain the existing filter, ordering, projection and relations. Use `findOneBy(where)` for `findBy()`. Both return `null` for an empty result.
- For Sequelize, Mongoose and MongoDB, use `findOne()` and keep the existing filter, ordering and projection. Retain Sequelize `include` and `raw: true` where present. Keep Mongoose `populate()` or `lean()`. The query returns `null` for an empty result.
- For MikroORM, set `limit: 1` on the existing `find()` options. Preserve the filter, ordering, selected fields and population.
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
