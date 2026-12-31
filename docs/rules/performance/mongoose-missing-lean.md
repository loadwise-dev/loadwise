---
id: mongoose-missing-lean
title: mongoose-missing-lean
description: "A Mongoose read query is returned or serialized without .lean(), paying full Document hydration overhead."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

A Mongoose `.find()`, `.findOne()`, or `.findById()` read query is returned or JSON-serialized without `.lean()`.

This rule is hidden by default except when Loadwise confirms the following behavior. The repository hydrates a document only to convert it to a plain object with toObject(). Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The suggested `.lean()` edit requires review. Check whether callers use document methods or rely on getters, virtuals or serialization transforms. Compare the actual response fields, including any fields a transform removes. See [mongoose-hydrate-for-to-object](mongoose-hydrate-for-to-object.md) for explicit conversions.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mongoose-missing-lean": "off" }
}
```
