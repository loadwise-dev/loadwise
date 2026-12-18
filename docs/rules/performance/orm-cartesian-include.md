---
id: orm-cartesian-include
title: orm-cartesian-include
description: "One query joins multiple collection relations, so the returned rows multiply."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

One TypeORM, Sequelize, MikroORM or Objection query joins two or more collection relations (`leftJoinAndSelect`, `relations`, `include`, `populate`, `withGraphJoined`), so the rows multiply as the product of their sizes.

- MikroORM: `find`, `findOne`, `findOneOrFail`, `findAll` or `findAndCount` whose `populate` names two sibling `@OneToMany` or `@ManyToMany` relations and whose options set `strategy: 'joined'` or MikroORM’s own `LoadStrategy.JOINED` enum member. A known MongoDB driver is excluded. Without an explicit strategy the call stays quiet: v7 defaults to `balanced`, which loads collections with separate queries, and a v6 project can change its `joined` default in the ORM config, which is not read. Inherited relation decorators count unless a subclass overrides the member. The rule recognizes package-backed decorator aliases and namespace calls. A relation with its own `strategy` or opaque options is skipped, as is a populate array with an unresolved path. Entities defined with `EntitySchema` or `defineEntity`, and populate objects that spread other values, are skipped.
- Objection: `withGraphJoined` whose relation expression (a string, a string constant or an inline object) names two sibling `HasManyRelation`, `ManyToManyRelation` or `BelongsToManyRelation` mappings in the model's own `relationMappings`. `withGraphFetched` runs a query per relation and is fine; recursive expressions (`^`) are skipped.

The rule skips relation expressions, including nested populate objects, that exceed its nesting limit of 32 or use names reserved by plain-object relation trees. Objection relation strings longer than 4,096 characters are also skipped.

For MikroORM and Objection only sibling collections count: a collection nested under another one repeats the parent columns but does not multiply the rows.

Not checked: Prisma, Drizzle relational queries and Mongoose `populate`, which load relations with separate queries or JSON subqueries; Knex, Kysely and the SQL drivers, whose joins are written by hand without a relation model that tells one-to-many from one-to-one.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Load the second collection in its own query (`relationLoadStrategy: 'query'`, Sequelize `separate: true`, MikroORM `strategy: 'select-in'`, Objection `withGraphFetched`).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-cartesian-include": "off" }
}
```
