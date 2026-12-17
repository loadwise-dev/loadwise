---
id: orm-top-k-materialization
title: orm-top-k-materialization
description: "An ORM, query builder or MongoDB query loads all rows that JavaScript then sorts and truncates."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: manual
related: [prisma-top-k-materialization, pg-top-k-materialization, orm-filter-materialization]
---

## What it flags

`(await query).sort((a, b) => b.field - a.field).slice(0, k)` (or `[0]` after the sort) where the query has no limit. Every row is sent and sorted in JavaScript to keep the top few. The rule recognizes a positive safe integer literal, or an unreassigned `const`, parameter or local `let` whose narrowed type is restricted to such literals. Exported, ambient and script-global bindings are left alone because another file can assign them.

It covers the same list reads as [`orm-first-materialization`](orm-first-materialization.md) for TypeORM, Sequelize, Mongoose, MikroORM, MongoDB, Knex, Kysely, Drizzle and Objection, with the same conditions as [`orm-filter-materialization`](orm-filter-materialization.md): whole rows, and a stored field rather than a getter or method. Prisma and pg have [`prisma-top-k-materialization`](prisma-top-k-materialization.md) and [`pg-top-k-materialization`](pg-top-k-materialization.md); postgres.js tagged queries are reported by the pg rule.

Known text fields are skipped because subtraction coerces strings to numbers, while database ordering can sort them lexically. The rule skips joins and populated relations, which can change the field value or the number of loaded rows. The rule does not cover better-sqlite3 or mysql2, whose order lives in SQL text.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Sort and limit in the query (`order`/`take`, `order`/`limit`, `orderBy`/`limit`, or `.sort().limit()`) in the comparator's direction. Use ascending order for `a.field - b.field` and descending order for `b.field - a.field`. Retain the original query's ordering columns and directions as tie-break keys so equal values keep their order at the cutoff. Preserve NULL ordering.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-top-k-materialization": "off" }
}
```
