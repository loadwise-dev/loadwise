---
id: mongoose-scope-unverified
title: mongoose-scope-unverified
description: "A Mongoose model call lacks the row scope required by the declared policy."
checker: security
group: "Rules"
impact: high
fixable: none
---

## What it flags

A Mongoose model call on a model named in `mongooseScopes` must pin the configured path to the scalar returned by the trusted helper. The model name comes from `model('Invoice', schema)` (or `mongoose.model`, `connection.model`) assigned to a variable, or from NestJS `@InjectModel(Invoice.name)`.

- `find`, `findOne`, `countDocuments`, `exists`, `distinct`, `deleteOne`, `deleteMany`, `findOneAndDelete`, `updateOne`, `updateMany`, `findOneAndUpdate`, `replaceOne` and `findOneAndReplace` need a filter whose top-level `organizationId` (or `{ $eq: value }`) is the helper's value, inside `$and`, or in every `$or` branch.
- Updates may not set, unset or rename the path to another value, including bare fields, which Mongoose casts into `$set`. `create` and `insertMany` documents must set the path from the helper.
- `findById`, `findByIdAndUpdate` and `findByIdAndDelete` report: an `_id` lookup does not prove the scope. `estimatedDocumentCount` counts every document.
- `aggregate` needs a first `$match` stage with the scope; `$lookup`, `$graphLookup` and `$unionWith` stages, `populate()` and filter conditions chained after the call, such as `.where(...)`, make the finding contextual.

For a direct `find` or `findOne`, the checker accepts a single unconditional `pre` hook registered in the same statement block before compiling the model into a `const` binding when its body is a single `this.where(...)` expression statement that applies the configured scope. The hook may name the operation directly or in a literal array. Hook-based proof requires immediate query use, such as an await or an argument-free exec call. Returned or stored queries need explicit filter evidence. The checker also inspects consecutive mutations on a local `const` query before it is directly awaited, returned or executed in the same block. A projection and query steps such as `.lean()`, `.sort()` and `.limit()` preserve this proof. Populated paths still need separate review. Other middleware and plugins do not establish scope. Creates still need an explicit scoped document. The helper must return a scalar such as a string, so an `ObjectId` scope value is not verified.

Contextual findings are excluded from the default security exit status. Use `--include-contextual` to include them in the report and apply the configured failure threshold.

## Configuration

```json
{
  "performance": {
    "mongooseScopes": {
      "Invoice": { "field": "organizationId", "from": "@app/auth", "export": "requireOrg" }
    }
  }
}
```

With this policy, `Invoice.find({ organizationId: requireOrg() })` verifies the row scope when types are available and strict null checks are enabled. The check assumes the helper authenticates the caller.
