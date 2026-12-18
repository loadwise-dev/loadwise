---
id: list-query-overfetch
title: list-query-overfetch
description: "A list query loads large columns or nested relations without a narrow projection."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

A Prisma `findMany` or TypeORM `find` without `select` loads `Json`, `Bytes` or text columns, or relations two levels deep. Column checks need a parseable schema; pages up to 100 rows skip them.

Sequelize `findAll` and `findAndCountAll` without `attributes` are reported when the model defines `JSON`, `JSONB`, `BLOB` or `TEXT` columns, as is an `attributes: { exclude: [...] }` list that keeps one of them; list the columns the page shows in `attributes`. Mongoose `find()` without a projection argument or `.select()` is reported when the schema defines `Buffer`, `Mixed`, `Object`, `{}` or `Map` fields or arrays of subdocuments; pick the list fields with `.select()`, since `.lean()` alone still loads every field. Both stay quiet with a numeric limit of 100 or less, a limit or options object that cannot be read, or a model that cannot be resolved, and a Mongoose query is reported only when it is awaited where it is built.

Drizzle `db.select().from(table)` with no field map and `db.query.<table>.findMany()` without `columns` are flagged when the table's `pgTable`, `mysqlTable` or `sqliteTable` definition has a `json`, `jsonb`, `bytea` or `blob` column, a MySQL `text` column, a SQLite `text` column in JSON mode, or a `customType` that stores bytes or JSON. Postgres and SQLite `text` columns do not count, since they are the everyday string type. The fix is a field map, `db.select({ id: posts.id, title: posts.title })`, or `columns: { id: true, title: true }`. A join, a lookup by primary key or unique column, and a read of only the first row stay quiet.

MikroORM `em.find(Entity, where)` and `em.findAll(Entity)` without `fields` or `exclude` are flagged when the `@Entity()` class, `EntitySchema` or `defineEntity` declares a property of type `json`, `jsonb`, `text`, `blob` or `uint8array` (as a string, `JsonType`, `TextType`, `BlobType`, `Uint8ArrayType`, `types.json` or `p.json()`), or with a `columnType` of `json`, `jsonb`, `text`, `mediumtext`, `longtext`, `blob`, `mediumblob`, `longblob` or `bytea`. Lazy properties do not count. A filter on the primary key or a unique property (or on `id`), and a read of only the first row, stay quiet. The fix is `fields: ['id', 'title']`, `exclude` for the large properties, or `lazy: true` on them.

For Drizzle and MikroORM, a `limit` of 100 or less, a non-literal `limit` or options object, and a table or entity that cannot be resolved stay quiet.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "list-query-overfetch": "off" }
}
```
