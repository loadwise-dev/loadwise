---
id: list-query-overfetch
title: list-query-overfetch
description: "A list query loads large columns or nested relations without a narrow projection."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A Prisma `findMany` or TypeORM `find` without `select` loads `Json`, `Bytes` or text columns, or relations two levels deep. Column checks need a parseable schema; pages up to 100 rows skip them.

Sequelize `findAll` and `findAndCountAll` without `attributes` are reported when the model defines `JSON`, `JSONB`, `BLOB` or `TEXT` columns, as is an `attributes: { exclude: [...] }` list that keeps one of them; list the columns the page shows in `attributes`. Mongoose `find()` without a projection argument or `.select()` is reported when the schema defines `Buffer`, `Mixed`, `Object`, `{}` or `Map` fields or arrays of subdocuments; pick the list fields with `.select()`, since `.lean()` alone still loads every field. Both stay quiet with a numeric limit of 100 or less, a limit or options object that cannot be read, or a model that cannot be resolved, and a Mongoose query is reported only when it is awaited where it is built.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "list-query-overfetch": "off" }
}
```
