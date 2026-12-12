---
id: mongoose-hydrate-for-to-object
title: mongoose-hydrate-for-to-object
description: "A Mongoose query hydrates full Documents only to convert them immediately via .toObject() or .toJSON()."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

A Mongoose `find`, `findOne` or `findById` result is only null-checked and converted with `.toObject()` or `.toJSON()`.

## How to review or fix

For a directly mapped `find()` result such as `(await User.find(filter)).map(user => user.toObject())`, the generated edit adds `.lean()` and removes the conversion. Stored or nullable results need manual review. The rule skips schemas that customize `toObject` or `toJSON`.

A lean result skips schema defaults, getters and virtuals. Check whether callers need them. Approve the edit by ID or interactively after reviewing the diff. Both `--yes` and `--all` leave it for individual review.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mongoose-hydrate-for-to-object": "off" }
}
```
