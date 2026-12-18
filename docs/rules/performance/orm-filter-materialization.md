---
id: orm-filter-materialization
title: orm-filter-materialization
description: "An ORM, query builder or MongoDB query loads rows that JavaScript then filters by one field."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: manual
related: [prisma-filter-materialization, pg-filter-materialization, orm-top-k-materialization]
---

## What it flags

`(await query).filter((row) => row.field === value)` where the query has no limit and the value is a literal: the database sends every row only for JavaScript to keep a few.

It covers the same list reads as [`orm-first-materialization`](orm-first-materialization.md) for TypeORM, Sequelize, Mongoose, MikroORM, MongoDB, Knex, Kysely, Drizzle and Objection. The query must load whole rows (no `select`, `attributes`, `fields` or projection), and the field must be a stored property of the row type, not a getter or method, since a computed value cannot move into the query. A query that already compares the field for equality to the same literal is skipped. Prisma and pg have [`prisma-filter-materialization`](prisma-filter-materialization.md) and [`pg-filter-materialization`](pg-filter-materialization.md); postgres.js tagged queries are reported by the pg rule.

With simple Knex or Objection `orWhere()` chains, every alternate branch must repeat that comparison before the rule suppresses the finding.

The rule skips joins and populated relations because the loaded field can have a different value from the stored column or reference. It also skips better-sqlite3 and mysql2, whose filters live in SQL text.

A Mongoose virtual declared on the document interface looks like a stored field to the rule, so it can be reported; check that the field is stored before moving the test into the query.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add the equality to the query's filter as a conjunction, so a filter that already constrains the field keeps its condition: Sequelize `{ [Op.and]: [where, { field: value }] }`, Mongo and MikroORM `{ $and: [filter, { field: value }] }`, TypeORM `And()` when the field is already filtered, `.where(column, value)` on a builder, or Drizzle `and(where, eq(...))`. Check NULL handling, collation and type coercion: the database compares with its own rules, `===` follows JavaScript comparison rules. When a TypeORM `where` is an array, apply the added equality to each OR alternative and keep the existing conditions.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-filter-materialization": "off" }
}
```
