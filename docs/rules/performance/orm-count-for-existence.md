---
id: orm-count-for-existence
title: orm-count-for-existence
description: "An ORM or MongoDB query counts all matches only to check whether any row exists."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: manual
related: [prisma-count-for-existence, typeorm-existence-materialization, orm-count-materialization]
---

## What it flags

A count compared with zero, such as `(await repo.count({ where })) > 0` or `=== 0`: the database counts every match when one would answer the question.

Covered counts, each recognised from the library's types and only with options the existence read keeps:

- TypeORM `Repository.count({ where })` and `countBy(where)`, when the repository type has `exists`/`existsBy` (TypeORM 0.3.11 and later);
- Sequelize `Model.count({ where })`;
- Mongoose `Model.countDocuments(filter)`;
- MikroORM `em.count(Entity, where)` and `repository.count(where)`;
- MongoDB `collection.countDocuments(filter)`.

Prisma has [`prisma-count-for-existence`](prisma-count-for-existence.md).

Not covered: Drizzle `db.$count()`, Knex and Kysely counts (their results are rows holding the count, not numbers), and a count stored in a variable before the comparison.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Read one match instead: TypeORM `exists()`/`existsBy()`, Mongoose `Model.exists(filter)`, Sequelize `findOne` with only the primary key selected, MikroORM `find` with `limit: 1` and only the primary key in `fields` (its `findOne` rejects an empty filter), MongoDB `countDocuments(filter, { limit: 1 })` or `findOne` with a key projection. Preserve the condition's polarity. If the original comparison is true at zero matches, test for absence (a false existence boolean, a null result, an empty array or a capped count of zero). If the comparison is true when at least one row matches, test for presence.

With MikroORM's EntityManager, pass the same entity and filter to `em.find(Entity, where, { limit: 1, fields: [primaryKey] })`. A count without a filter can use `em.findAll(Entity, { limit: 1, fields: [primaryKey] })`. Repositories already know the entity and take the filter first.

For EntityManager calls, this also covers inline tuple spreads such as `em.count(...[Entity, where] as const)` when the call supplies only the entity and an optional filter.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-count-for-existence": "off" }
}
```
