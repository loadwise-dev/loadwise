---
id: orm-unfiltered-write
title: orm-unfiltered-write
description: "An ORM, query builder or SQL driver update or delete runs without any filter, so it changes every row."
checker: reliability
group: "Source rules"
impact: critical
fixable: manual
---

## What it flags

An update or delete that is written in one expression and has no filter at all, so it rewrites or removes every row or document:

- Prisma: `updateMany({ data })`, `deleteMany()` or `deleteMany({})` without `where`, or with `where: {}`.
- Mongoose and the MongoDB driver: `updateMany({}, update)`, `deleteMany({})` or `deleteMany()`.
- MikroORM: `em.nativeDelete(Entity, {})`, `em.nativeUpdate(Entity, {}, data)` and the repository forms.
- Knex: an awaited `knex('table').update(...)` or `.del()` chain with no `where*` call.
- Objection: an awaited `Model.query().patch(...)`, `.update(...)` or `.delete()` chain with no `where*` call.
- Kysely: `updateTable(...).set(...)` or `deleteFrom(...)` executed with no `.where`.
- TypeORM query builder: `createQueryBuilder().update(...).set(...)` or `.delete().from(...)` executed with no `.where`.
- pg, mysql2, better-sqlite3 and postgres.js: a literal `DELETE FROM table` or `UPDATE table SET ...` with no `WHERE`.

Each library needs evidence from its types: the called method must be declared by the library's package (Prisma: by its generated client). Drizzle has its own rule, [`drizzle-unfiltered-write`](drizzle-unfiltered-write.md).

The rule stays quiet when the statement cannot be read in full: a builder kept in a variable, a chain with any step it does not know (such as `.modify()`, `.findById()` or `.$if()`), a filter passed as a variable or spread, an interpolated SQL fragment outside a `SET` value, and a SQL statement with `LIMIT`. Instance queries (Objection `$query()` and `$relatedQuery()`) are already scoped to rows. A write in a test source, seed or migration is reported as contextual.

Not covered: Sequelize, whose `destroy` and `update` throw without a `where` (or `truncate`); TypeORM `Repository.delete` and `update`, which reject empty criteria; and MikroORM's query builder.

## How to review or fix

Add the filter the operation was meant to have. When clearing or rewriting the whole table is intended, keep the statement and put `// loadwise-reviewed orm-unfiltered-write -- <reason>` on the line above it, so the intent is recorded.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-unfiltered-write": "off" }
}
```
