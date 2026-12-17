---
id: mongodb-scope-unverified
title: mongodb-scope-unverified
description: "A MongoDB collection call lacks the row scope required by the declared policy."
checker: security
group: "Rules"
impact: high
fixable: none
---

## What it flags

A MongoDB driver call on a collection named in `mongodbScopes` must pin the configured field to the scalar returned by the trusted helper. The collection is recognized from a literal `db.collection('invoices')`, used directly or through a `const`.

- `find`, `findOne`, `countDocuments`, `distinct`, `deleteOne`, `deleteMany`, `findOneAndDelete`, `updateOne`, `updateMany`, `findOneAndUpdate`, `replaceOne` and `findOneAndReplace` need a filter whose top-level field (or `{ $eq: value }`) is the helper's value, inside `$and`, or in every `$or` branch.
- Update documents must use update operators and may not set, unset or rename the field to another value; replacements, `insertOne` and `insertMany` documents must set the field from the helper. `estimatedDocumentCount` counts every document.
- `aggregate` needs a first `$match` stage with the scope; `$lookup`, `$graphLookup` and `$unionWith` stages make the finding contextual.

Collections reached through class properties or function parameters are not checked, and `bulkWrite` is not checked. The helper must return a scalar such as a string, so an `ObjectId` scope value is not verified.

Contextual findings are excluded from the default security exit status. Use `--all-findings` to include them in the report and apply the configured failure threshold.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

```json
{
  "performance": {
    "mongodbScopes": {
      "invoices": { "field": "organizationId", "from": "@app/auth", "export": "requireOrg" }
    }
  }
}
```

With this policy, `db.collection('invoices').find({ organizationId: requireOrg() })` verifies the row scope when types are available and strict null checks are enabled. The check assumes the helper authenticates the caller.
