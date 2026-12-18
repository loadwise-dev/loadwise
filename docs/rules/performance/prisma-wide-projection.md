---
id: prisma-wide-projection
title: prisma-wide-projection
description: "A Prisma read loads large columns that the code never reads."
checker: performance
group: "Source checks"
impact: low
fixable: manual
related: [list-query-overfetch, typeorm-wide-projection]
---

## What it flags

A Prisma `findUnique`, `findUniqueOrThrow`, `findFirst`, `findFirstOrThrow` or `findMany` without `select` loads a model's `Json`, `Bytes` or long-text (`@db.Text` and similar) columns, while the `const` result is only read through plain field access (`user.name`, or a row in `for…of` and `map`) that never touches them. Presence checks such as `if (!user)` and `user && user.name` and plain writes such as `user.body = null` do not count as reads, and a destructured field counts when its binding is read or has a default initializer that omission could trigger. A plain assignment to that binding does not count as a read, while a compound assignment such as `body += suffix` uses the loaded value. A `map` callback is followed when it is a one-parameter arrow, or a one-parameter function expression that does not use `arguments` and gets no `thisArg`. The finding names the unused large columns and suggests `select` with the fields read or `omit` of the large columns.

The rule stays quiet when it cannot follow the result: it is returned, passed to a function, spread, serialized or stored, read by a computed key, or loaded with `include`. Only an inline options object is read, so a query whose options are held in a variable or contain a spread is skipped. It also needs a parseable `schema.prisma` with a PostgreSQL, CockroachDB, MySQL, SQLite or MongoDB provider. An `omit` entry set to `false` keeps its column, and a `findMany` with a literal `take: 0` loads no rows, so it is skipped. If any project file passes an `omit` option to a constructor or `super()` call, such as `new PrismaClient({ omit })` or an options variable holding one, the rule stays quiet for the whole project, whatever the class is called, since it does not track which client a call uses. A `findMany` with inline options, no `omit` and no `take` of 100 rows or fewer is left to `list-query-overfetch`, unless that rule is turned off for the file.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-wide-projection": "off" }
}
```
