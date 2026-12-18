---
id: orm-unused-count
title: orm-unused-count
description: "A Sequelize, MikroORM or Objection rows-plus-total query discards its total."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: manual
---

## What it flags

A typed rows-plus-total call whose awaited destructuring keeps only the rows, so the extra COUNT query runs for nothing:

- Sequelize `findAndCountAll()` destructured as `{ rows }`;
- MikroORM `findAndCount()` destructured as `[rows]`;
- Objection `page()` or `range()` destructured as `{ results }`.

TypeORM has its own rule, `typeorm-unused-count`. Prisma, Drizzle, Mongoose, Knex, Kysely and the SQL drivers have no call that returns rows and a total together.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use the rows-only call with the same filter, order and paging: `findAll()` in Sequelize, `find()` in MikroORM, and `.limit()` with `.offset()` in Objection.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-unused-count": "off" }
}
```
