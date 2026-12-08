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

A Prisma `findUnique`, `findUniqueOrThrow`, `findFirst`, `findFirstOrThrow` or `findMany` without `select` loads a model's `Json`, `Bytes` or long-text (`@db.Text` and similar) columns, while the `const` result is only read through plain field access (`user.name`, or a row in `for…of` and `map`) that never touches them. The finding names the unused large columns and suggests `select` with the fields read or `omit` of the large columns.

The rule stays quiet when it cannot follow the result: it is returned, passed to a function, spread, serialized or stored, read by a computed key, or loaded with `include`. Only an inline options object is read, so a query whose options are held in a variable or contain a spread is skipped. It also needs a parseable `schema.prisma`. If any project file passes an `omit` option to a constructor or `super()` call, such as `new PrismaClient({ omit })` or an options variable holding one, the rule stays quiet for the whole project, whatever the class is called, since it does not track which client a call uses. A `findMany` that `list-query-overfetch` already reports is left to that rule.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-wide-projection": "off" }
}
```
