---
id: orm-deep-offset
title: orm-deep-offset
description: "A list query pages with a large or unbounded offset, so the database reads and discards every skipped row."
checker: performance
group: "Source checks"
impact: high
fixable: manual
---

## What it flags

A Prisma `skip`, TypeORM, Sequelize, Mongoose, Drizzle, Knex, Kysely, Objection (`offset()` and `page(n, size)`), MikroORM (the `offset` option of `find()`, `findAndCount()` and `findAll()`, and query builder `offset()` or `limit(n, offset)`) or MongoDB driver (`skip()` or the `skip` option of `find()`) offset, a pg `OFFSET $n`, a mysql2 or better-sqlite3 `OFFSET ?` or `LIMIT ?, ?` placeholder, or a postgres.js sql`… offset ${n}` value takes request input with no upper bound, or is a literal above 10000. Objection `page(n, size)` skips `n * size` rows when the page and size resolve to numeric literals. For a nonzero literal page, the rule checks an uncapped request-derived page size as an input to the offset. Placeholders are counted the way the drivers bind them: mysql2's `??` identifier takes one value, a SQLite `?2` names its value, and a better-sqlite3 statement may be prepared into a `const` before `all()` runs it. The database reads and discards every skipped row; use keyset (cursor) pagination. Schemas whose limit cannot be read are contextual. postgres.js queries are checked only in the request handler itself, not one hop away in a service method.

The checker can follow a request value into one service method. It normally marks these findings as contextual. In NestJS, it can report a directly forwarded query offset when the visible path shows only integer parsing or a numeric DTO field with a minimum and no visible maximum. `@Min` cannot cap an offset, even when a validation pipe enforces it.

Check upstream middleware, guards and transforms for a maximum before changing pagination. The checker recognizes some directly registered pipes and interceptor writes, including assignments, increments and `Object.assign` on the query. It cannot establish the full runtime pipeline. Dynamic registrations, provider factories and aliases, spreads, and inherited interceptor logic may hide a cap. Confirm that validation actually runs before relying on DTO metadata.

The rule follows `const` aliases of numeric literals and checks the effective option after inline spreads. For example, `{ skip: 50000, ...{ skip: 0 } }` uses zero, while `{ ...options, skip: 50000 }` uses 50000. An unknown spread after `skip` can override it.

For PostgreSQL, the checker also reads inline query objects with `text` and `values`. It ignores placeholders inside quoted text or comments and checks a bound value only when it can identify its position and the placeholder supplies the whole offset expression.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-deep-offset": "off" }
}
```

This rule checks JavaScript and TypeScript files only; other languages are not checked. An object with a `level` and `options` sets the literal-offset threshold. It takes a `maxOffset` option, a positive integer number of skipped rows. The rule then reports a numeric literal offset above `maxOffset`, wherever the list query is written. Without the option, the threshold is 10000.

```json
{
  "rules": {
    "orm-deep-offset": { "level": "warn", "options": { "maxOffset": 5000 } }
  }
}
```

`maxOffset` applies only to numeric literal offsets. An offset that comes from request input with no upper bound is reported whatever `maxOffset` is set to. `level` is required: `"warn"` reports findings without changing the exit code. An `overrides` entry can set a different `maxOffset` for the files it matches, and its options win over the top-level ones.
