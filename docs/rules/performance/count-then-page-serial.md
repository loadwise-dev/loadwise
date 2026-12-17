---
id: count-then-page-serial
title: count-then-page-serial
description: "A count and a page query with the same filter run one after the other."
checker: performance
group: "Async work and sorting"
impact: low
fixable: inline
---

## What it flags

A `count()` and a page query with the same filter run one after the other. Covered: TypeORM query builder or repository, Prisma, Sequelize `count()` with `findAll()` paged by `offset` or `limit`, Mongoose and MongoDB driver `countDocuments(filter)` with `find(filter)` paged by `skip()` or `limit()`, and MikroORM `count()` with `find()` paged by a `limit` or `offset` option on the same entity manager or repository.

Knex, Kysely, Objection, Drizzle and raw SQL drivers are not checked: proving that a separate count query and a page query use the same filter would mean comparing whole builder chains or SQL texts, which cannot be done reliably. A Sequelize page with `group` or `having`, a count whose filter calls a function or updates a value (so the two queries may filter differently), or a MikroORM page with options other than `limit`, `offset`, `orderBy`, `populate`, `fields` and `exclude`, is skipped because those can change which rows are counted.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `getManyAndCount()` or `findAndCount()` (TypeORM and MikroORM) or `findAndCountAll()` (Sequelize), or start both calls together with `Promise.all` outside an interactive transaction. The inline fix uses `Promise.all` for Prisma, Sequelize, Mongoose, MongoDB and MikroORM.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "count-then-page-serial": "off" }
}
```
