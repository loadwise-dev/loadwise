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

A filter passed to a MongoDB driver (`mongodb`) collection method (`find`, `findOne`, `updateOne`, `updateMany`, `deleteOne`, `deleteMany`, `replaceOne`, `countDocuments`, the `findOneAnd*` methods, or an `aggregate()` `$match` stage) compares `_id` to a string variable, directly or through `$eq`, `$ne`, `$in` or `$nin` (array elements or a `string[]` operand). The driver never casts strings, so the filter matches nothing when the collection stores ObjectId ids.

The driver has no schema, so the rule reports only when the collection is known to store ObjectIds:

- the collection is typed `Collection<{ _id: ObjectId }>`, or
- another `_id` filter or `insertOne` document on the same collection in the same file builds an ObjectId (`new ObjectId(id)`, `ObjectId.createFromHexString(id)`). The same collection means the same name on the same database handle (`db.collection('name')`, directly or through a `const`), or the same variable binding.

String literals are left alone, since a collection can hold a few documents with fixed string ids.

## How to review or fix

Wrap the value in `new ObjectId(id)`, and reject ids that are not 24-character hex strings first (`ObjectId.isValid`). Mongoose casts `_id` in queries itself, except in `aggregate()`, which [`mongoose-aggregate-uncast-id`](mongoose-aggregate-uncast-id.md) covers.

## Not covered

- MikroORM casts `_id` from entity metadata.
- Evidence in another file: a collection whose ObjectId filters all live in other files is not reported.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mongodb-uncast-id": "off" }
}
```
