---
id: nosql-operator-injection
title: nosql-operator-injection
description: "Request data can introduce query operators into a NoSQL filter."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

Request data that can arrive as an object is a filter or a filter value for the targets below, and request text is a `$where` expression, which runs as JavaScript on MongoDB-compatible stores only:

- a Mongoose model or MongoDB driver collection;
- a MikroORM `EntityManager` (`em.find(User, filter)`) or `EntityRepository` (`repo.find(filter)`) with any driver, SQL included, since MikroORM reads `$ne`, `$gt` and `$or` keys as operators everywhere: `find`, `findOne`, `findOneOrFail`, `findAndCount`, `findByCursor`, `count`, `nativeUpdate` and `nativeDelete`;
- a TypeORM `MongoRepository` or `MongoEntityManager`, including the `where` document of find options (also written `{ where }` or `{ 'where': ... }`). Mongo logical conditions use operators such as `$or` within that document. Option values must have the runtime shape TypeORM accepts. An options-only object can contain optional values. A field such as `select` or `order` can resolve to either an object option or a scalar filter value. Other fields can still supply filter conditions.

A MikroORM or TypeORM receiver is recognized only by its declared type or import (`EntityManager`, `EntityRepository`, `MongoRepository`, `MongoEntityManager`); a receiver without that evidence stays quiet.

Contextual when applicable Express sanitizer registration is visible. TypeORM SQL repositories are not covered: their operators are `FindOperator` instances, which JSON cannot produce. Sequelize is not covered because its operators are Symbols, which JSON cannot produce. Prisma has its own rule, `prisma-operator-injection`, and `mysql`/`mysql2` object placeholders have `mysql-object-placeholder-injection`.

A filter value can be cleared by a completed Joi or Zod string validation immediately before the query. The check must validate the original constant binding in a literal input object against a plain string field and stop execution on failure. Unchecked validation results and request-derived strings used in `$where` remain reportable.

A `typeof value === 'string'` check that the query runs under (inside the `if`, or after an early exit on `!==`) clears the value too, unless an intervening assignment replaces the checked binding, its property or an object that contains it. A write to an unrelated sibling property leaves the check in effect.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Fix: wrap the value in `$eq`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "nosql-operator-injection": "off" }
}
```
