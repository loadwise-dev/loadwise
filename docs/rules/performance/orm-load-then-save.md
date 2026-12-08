---
id: orm-load-then-save
title: orm-load-then-save
description: "A Sequelize or Mongoose record is loaded only to change a few fields and save it back."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: manual
---

## What it flags

A record is loaded by `const x = await Model.findByPk(id)` or `Model.findOne({ where })` (Sequelize), or `Model.findById(id)` or `Model.findOne(filter)` (Mongoose), then only null-checked and given new scalar field values, then `await x.save()`. A primary-key lookup followed by a simple save can often become one write. Sequelize fields defined by a static DataTypes attribute in an inline init or define block can also be recognized without a class field declaration.

The rule stays quiet when `save()` can do more than the write:

- Sequelize: any `before`/`after` `Save`, `Update`, `Upsert` or `Validate` hook, `addHook`, a `hooks:` option or a version field in the project, or a changed virtual or custom-accessor attribute on the loaded model. The rule also accounts for finder and bulk-update hooks.
- Mongoose: read, save, validation or update middleware, custom path validators, function-valued `required` settings, boolean or path-selective optimistic concurrency, and changed virtuals on the loaded schema.
- Mongoose counters (`+=`, `-=`, `++`, `--`): update validators do not run for `$inc`, so a rewrite would drop `min`/`max` checks.
- A field has both a plain assignment and a counter adjustment, or adjustments in both directions.
- A Mongoose assignment can yield `undefined`, or a Sequelize counter uses a field with a known validator.
- The record is used anywhere else, the load passes options (a lock, a transaction or a session), or the code runs in a loop.

TypeORM's repository shape is covered by [`typeorm-load-then-save`](typeorm-load-then-save.md).

## How to review or fix

- For Sequelize `findByPk(id)`, use an update or increment with the actual values and a predicate on the primary key. For `findOne`, retain the selection when the filter can match multiple rows and scope any replacement to the selected row’s complete primary key. Separate assignment and counter writes must share a transaction to preserve atomicity.
- For Mongoose, use `updateOne` with the original filter (or `{ _id: id }` for `findById`), the actual field values, and `runValidators: true`. Check `matchedCount` to preserve missing-document behavior.

Instance hooks and save middleware do not run for these calls.

## Not covered

- Objection: a loaded model is changed with `$query().patch()`, which is already a single UPDATE.
- MikroORM: loading and then flushing a diff is its unit of work.
- Prisma, Drizzle, Knex, Kysely and the drivers have no load-then-save API.
- Guards that do more than an immediate return or throw. Supported conditions include `!x` and `x == null`.
- Sequelize attributes that come from an opaque model definition and lack a usable declaration.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-load-then-save": "off" }
}
```
