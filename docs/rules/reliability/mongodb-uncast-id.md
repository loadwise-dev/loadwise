---
id: mongodb-uncast-id
title: mongodb-uncast-id
description: "A MongoDB driver filter compares an ObjectId _id to an uncast string."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A filter passed to a MongoDB driver (`mongodb`) collection method (`find`, `findOne`, `updateOne`, `updateMany`, `deleteOne`, `deleteMany`, `replaceOne`, `countDocuments`, `distinct`, the `findOneAnd*` methods, or an `aggregate()` `$match` stage) compares `_id` to a string variable, directly or through `$eq`, `$ne`, `$in` or `$nin`. The rule checks mutable and readonly string arrays, nested `$and`, `$or` and `$nor` clauses, and single-use `const` filter, pipeline or logical-branch literals declared inside a function or kept private to the current module.

The rule follows proven single-use stage and match objects, expands known pipeline and logical-filter array spreads, and checks the effective filter and comparison properties after object spreads. The driver does not cast strings to ObjectId. String operands of equality and inclusion comparisons cannot match ObjectId IDs. String operands of `$ne` or `$nin` fail to exclude the corresponding ObjectId IDs. Other operands and predicates can still constrain the query.

The driver has no schema, so the rule reports only when the collection is known to store ObjectIds:

- the collection is typed `Collection<{ _id: ObjectId }>` or uses an alias for that ObjectId type, or
- another `_id` filter or `insertOne` document on the same collection in the same file builds a MongoDB or BSON ObjectId (`new ObjectId(id)`, `ObjectId.createFromHexString(id)`). The same collection means the same name on the same database handle (`db.collection('name')`) or the same variable binding. Local `const` aliases share that identity when they preserve a stable handle. Reassigning a database variable cannot move evidence from a previously captured collection to the replacement handle.

String literals are left alone, since a collection can hold a few documents with fixed string ids.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Validate the string as a 24-character hex ID with `ObjectId.isValid`, then convert it with `new ObjectId(id)`. Convert each string operand in `$in` and `$nin` arrays. Mongoose casts `_id` in queries itself, except in `aggregate()`, which [`mongoose-aggregate-uncast-id`](mongoose-aggregate-uncast-id.md) covers.

## Not covered

- MikroORM casts `_id` from entity metadata.
- Evidence in another file: a collection whose ObjectId filters all live in other files is not reported.
- Named filters and pipelines with multiple references. A binding declared with `const` can still refer to an object or array changed by another reference.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mongodb-uncast-id": "off" }
}
```
