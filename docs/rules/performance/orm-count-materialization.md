---
id: orm-count-materialization
title: orm-count-materialization
description: "An ORM, query builder or MongoDB query loads rows only to count them."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: inline
related: [drizzle-query-in-loop, orm-query-in-loop, typeorm-transaction-in-loop, typeorm-existence-materialization, typeorm-wide-projection]
---

## What it flags

`(await query).length` when the database could count matching rows or documents directly. Covers TypeORM `find` and `findBy`, Sequelize `findAll`, Mongoose `Model.find`, MikroORM `find` and `findAll`, Knex and Kysely selects, Drizzle `db.select().from(table)`, Objection `Model.query()` chains and MongoDB `collection.find().toArray()`. Prisma and pg (including postgres.js tagged queries) have separate count rules.

The rule skips queries with joins, explicit population, limits, grouping, distinct, or a projection on a builder that can aggregate. Selecting fields with MikroORM's `fields` option or MongoDB's `project()` can still leave a plain count. MongoDB `find(filter, { projection })` also qualifies when projection is the only option and uses plain numeric inclusion or exclusion flags. Finder options and `projection` objects are matched only when passed as inline object literals. The rule skips recognized MongoDB filters containing `$where`, `$near` or `$nearSphere`, which `countDocuments` does not accept, and projected MongoDB queries whose filter cannot be read.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-count-materialization": "off" }
}
```
