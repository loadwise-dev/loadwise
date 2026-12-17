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

- Prisma: `updateMany({ data })`, `updateManyAndReturn({ data })`, `deleteMany()`, `deleteMany(undefined)` or `deleteMany({})` without `where`, or with `where: {}` or `where: undefined`.
- Mongoose and the MongoDB driver: `updateMany({}, update)`, `deleteMany({})`, `deleteMany(undefined)` or `deleteMany()`.
- MikroORM: `em.nativeDelete(Entity, {})`, `em.nativeUpdate(Entity, {}, data)` and the repository forms.
- Knex: an awaited `knex('table').update(...)` or `.del()` chain with no `where*` call.
- Objection: an awaited `Model.query().patch(...)`, `.update(...)` or `.delete()` chain with no `where*` call.
- Kysely: `updateTable(...).set(...)` or `deleteFrom(...)` executed with no `.where`.
- TypeORM query builder: `createQueryBuilder().update(...).set(...)`, `.delete().from(...)` or `.softDelete().from(...)` executed with no `.where`.
- pg, mysql2, better-sqlite3 and postgres.js: a literal `DELETE FROM table` or `UPDATE table SET ...` (SQLite `UPDATE OR IGNORE` too) with no `WHERE`, also after a `WITH` list with plain or double-quoted CTE names, in a pg query config (a literal `text` property or a shorthand for a constant string) and in better-sqlite3 `prepare(sql).run()` with or without values.

Each library needs evidence from its types: the called method must be declared by the library's package. Prisma needs its generated client or a client built from a verified `@prisma/client` import; a variable named `prisma` alone is not enough. A Knex chain must start from a Knex instance, an Objection chain from `query()` as Objection declares it, and a TypeORM chain from TypeORM's `createQueryBuilder()`, so a project factory or a model that overrides `query()` stays quiet. Drizzle has its own rule, [`drizzle-unfiltered-write`](drizzle-unfiltered-write.md).

The rule stays quiet when the statement cannot be read in full: a builder or Mongoose query kept in a variable, a chain with any step it does not know (such as `.where()` after `.session()`, `.modify()`, `.findById()` or `.$if()`), a filter passed as a variable, spread or computed name, a postgres.js fragment that is not executed itself or is interpolated outside a `SET` value, a nested `sql` fragment, a dollar-quoted SQL body, SQL with a backslash before a quote (where the string bounds depend on the database) and a SQL statement with `LIMIT`. Quoted SQL text, including MySQL backticks, is ignored and comments, including MySQL `#` comments, count as whitespace when looking for statement boundaries and `WHERE`; only a `WHERE` or `LIMIT` of the statement itself counts, so one inside a subquery of `SET` or a `WITH` body does not filter the write. A postgres.js value built with another tag, such as `String.raw`, is a bound value, not a fragment. Instance queries (Objection `$query()` and `$relatedQuery()`) are already scoped to rows. A write in a test source, seed or migration is reported as contextual.

Not covered: MySQL multi-table `UPDATE a JOIN b ...` and `DELETE a FROM a JOIN b ...`, whose join already limits the rows; Mongoose and MongoDB `updateMany(undefined, update)`, which the driver rejects; Sequelize, whose `destroy` and `update` throw without a `where` (or `truncate`); TypeORM `Repository.delete` and `update`, which reject empty criteria; and MikroORM's query builder.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add the filter the operation was meant to have. When clearing or rewriting the whole table is intended, keep the statement and put `// loadwise-reviewed orm-unfiltered-write -- <reason>` on the line above it, so the intent is recorded.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-unfiltered-write": "off" }
}
```
