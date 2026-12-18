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

A record is loaded by `const x = await Model.findByPk(id)` or `Model.findOne({ where })` (Sequelize), or `Model.findById(id)` or `Model.findOne(filter)` (Mongoose), then only given new scalar field values and saved with `await x.save()`. The rule accepts an immediate null guard when present. A primary-key lookup followed by a simple save can often become one write. The rule requires a visible stored field in a Sequelize init or define block or the loaded Mongoose schema. Sequelize attributes can be recognized without a class field declaration.

The rule stays quiet when `save()` can do more than the write:

- Sequelize: any `before`/`after` `Save`, `Update`, `Upsert` or `Validate` hook, `addHook`, a `hooks:` option or a version field in the project, explicit paranoid filtering, a custom save implementation, or a virtual, custom accessor or decorated field on the loaded model. Model and attribute validators also keep the rule quiet because a direct write can validate differently. The rule also accounts for finder and bulk-update hooks.
- Mongoose: hydration, read, save, validation or update middleware, custom path validators, required paths or opaque validation settings, boolean or path-selective optimistic concurrency, changed virtuals or custom path types, opaque schema helpers, and schema, connection or global plugins.
- Mongoose counters (`+=`, `-=`, `++`, `--`): update validators do not run for `$inc`, so a rewrite would drop `min`/`max` checks.
- A field is changed more than once. Combining adjustments can change numeric rounding.
- A Mongoose assignment can yield `undefined`, or a Sequelize counter is not explicitly non-null.
- The record is used anywhere else, the load passes options (a lock, a transaction or a session), or the code runs in a loop.

TypeORM's repository shape is covered by [`typeorm-load-then-save`](typeorm-load-then-save.md).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

- For Sequelize `findByPk(id)` with a single explicitly defined primary key, use an update or increment with that key. For assignments, pair the key with a changed-value predicate that compares values at write time, even when model timestamps are disabled. Apply counter adjustments independently of that assignment comparison. Keep the lookup and save when timestamps depend on the loaded value, when an unchanged assignment must preserve concurrent changes since the load, when database equality differs from instance equality (for example, with case-insensitive collation), or when you need to distinguish missing rows from unchanged rows. For `findOne`, nullable or unstable lookup values, and keys that are missing, composite or opaque, retain the selection and scope any replacement to the selected row’s complete primary key. Keep mixed assignments and counter changes in a single statement. A replayed increment can apply more than once after an ambiguous failure, so preserve idempotency when retrying. Preserve missing-row handling through a reliable matched-row count or retain the lookup.
- For a Mongoose `findById(id)` with a simple ID, use `updateOne` with `{ _id: id }` and `runValidators: true`. For `findOne` and complex ID expressions, keep the lookup and use the selected document’s `_id`. Check `matchedCount` to preserve missing-document behavior when replacing the read. Retain the lookup and save when timestamps or no-op behavior depend on the original loaded value. Keep existing assignment values and operand evaluation order. Findings omit source literals to avoid exposing application values in diagnostic output. Complex expressions remain in the original code to preserve their evaluation.

Instance hooks and save middleware do not run for these calls.

## Not covered

- Objection: a loaded model is changed with `$query().patch()`, which is already a single UPDATE.
- MikroORM: loading and then flushing a diff is its unit of work.
- Prisma, Drizzle, Knex, Kysely and the drivers have no load-then-save API.
- Guards that do more than an immediate return or throw. Supported conditions include `!x` and `x == null`.
- Fields whose stored definitions are hidden behind opaque model configuration.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-load-then-save": "off" }
}
```
