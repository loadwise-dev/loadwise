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
- `aggregate` needs a first `$match` stage with the scope; `$lookup`, `$graphLookup` and `$unionWith` stages, `populate()` make findings contextual. A known chained condition that replaces the authorized scope is an ordinary finding. Unreadable chained filters are contextual.

For a direct `find` or `findOne`, the checker accepts a single unconditional `pre` hook registered in the same statement block before compiling the model into a `const` binding when its body is a single `this.where(...)` expression statement that applies the configured scope. The hook may name the operation directly or in a literal array. Hook-based proof requires immediate query use, such as awaiting, calling then, or calling exec without arguments. Returned or stored queries need explicit filter evidence. The checker follows direct local query mutations before the first observed execution in the same block. A stored query passed into unsupported control flow or an opaque call is contextual. A visible filter-replacing query hook on a scoped read or write also requires contextual review. Fluent aggregation stages that add foreign or opaque data require separate review. A projection and query steps such as `.lean()`, `.sort()` and `.limit()` preserve this proof. Populated paths still need separate review. Other middleware and plugins do not establish scope. Creates still need an explicit scoped document. The helper must return a scalar such as a string, so an `ObjectId` scope value is not verified.

A clone of a previously executed local query also needs a scoped filter. For a directly observed clone execution in the same block, the checker reports a replacement filter or fluent condition that removes the configured scope. An opaque later change receives a contextual finding.

Contextual findings are excluded from the default security exit status. Use `--all-findings` to include them in the report and apply the configured failure threshold.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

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
