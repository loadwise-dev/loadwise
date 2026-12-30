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

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Loadwise can suggest adding `.lean()` to eligible queries. Before applying the edit, check whether callers use document methods or rely on getters, virtuals or serialization transforms. Compare the actual response fields, including any fields a transform removes. See [mongoose-hydrate-for-to-object](mongoose-hydrate-for-to-object.md) for explicit conversions.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mongoose-missing-lean": "off" }
}
```
