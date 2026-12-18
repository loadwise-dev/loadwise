---
id: mongoose-hydrate-for-to-object
title: mongoose-hydrate-for-to-object
description: "A Mongoose query hydrates full Documents only to convert them immediately via .toObject() or .toJSON()."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A Mongoose `find`, `findOne` or `findById` result is only null-checked and converted with `.toObject()` or `.toJSON()`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Loadwise leaves this change to you. It skips findings when it detects custom conversion settings in project source. Imported schemas and plugins can also change the output, including removing fields that callers should never receive.

Before switching to `.lean()`, compare the fields returned to callers with the current `.toObject()` or `.toJSON()` output. Test redactions, defaults, getters and virtuals. Keep the conversion if you cannot preserve those results.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mongoose-hydrate-for-to-object": "off" }
}
```
