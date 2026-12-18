---
id: mongoose-aggregate-uncast-id
title: mongoose-aggregate-uncast-id
description: "A Mongoose aggregate $match compares _id to an uncast string instead of an ObjectId."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A Mongoose `aggregate()` `$match` compares `_id` to a plain string. Aggregation does not cast, so the stage matches nothing; wrap the value in `new Types.ObjectId(id)`. Skipped when a schema declares a String `_id`. The MongoDB driver, which casts nowhere, is covered by [`mongodb-uncast-id`](mongodb-uncast-id.md).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mongoose-aggregate-uncast-id": "off" }
}
```
