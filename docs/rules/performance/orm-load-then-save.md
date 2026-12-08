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

A record is loaded by `const x = await Model.findByPk(id)` or `Model.findOne({ where })` (Sequelize), or `Model.findById(id)` or `Model.findOne(filter)` (Mongoose), then only null-checked and given new scalar field values, then `await x.save()`. That is a read and a write where one UPDATE does the job.

The rule stays quiet when `save()` can do more than the write:

- Sequelize: any `before`/`after` `Save`, `Update`, `Upsert` or `Validate` hook, `addHook`, a `hooks:` option or `version: true` in the project, or a `VIRTUAL` field among the changed ones.
- Mongoose: any `pre`/`post` `save` or `validate` middleware, a custom `validate:` or function `required:` in the project, `optimisticConcurrency: true`, or a virtual among the changed fields.
- Mongoose counters (`+=`, `-=`, `++`, `--`): update validators do not run for `$inc`, so a rewrite would drop `min`/`max` checks.
- A field is both incremented and decremented before the save.
- The record is used anywhere else, the load passes options (a lock, a transaction or a session), or the code runs in a loop.

TypeORM's repository shape is covered by [`typeorm-load-then-save`](typeorm-load-then-save.md).

## How to review or fix

- Sequelize: `Model.update({ field }, { where })`, or `Model.increment({ field: by }, { where })` for a counter (`{ field: -by }` for a decrement). `Model.update` runs attribute validators and setters by default. Check the returned count when the record may be missing.
- Mongoose: `Model.updateOne(filter, { $set: { field } }, { runValidators: true })`, Check `matchedCount` when the document may be missing.

Instance hooks and save middleware do not run for these calls.

## Not covered

- Objection: a loaded model is changed with `$query().patch()`, which is already a single UPDATE.
- MikroORM: loading and then flushing a diff is its unit of work.
- Prisma, Drizzle, Knex, Kysely and the drivers have no load-then-save API.
- Guards other than `if (!x) throw ...` or `if (!x) return ...`, such as `if (x == null)`, are not recognised.
- A Sequelize model defined with `init()` or `define()` without `declare`d class fields has no typed attributes, so its changes are not reported.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-load-then-save": "off" }
}
```
