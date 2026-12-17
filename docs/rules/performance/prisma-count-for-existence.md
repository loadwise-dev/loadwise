---
id: prisma-count-for-existence
title: prisma-count-for-existence
description: "A Prisma query counts all matches only to check whether any row exists."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: inline
---

## What it flags

An awaited numeric Prisma `count()` with no options or only `where` is used solely as a zero-or-nonzero test.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Read one row with the same filter and a small projection when only existence matters.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-count-for-existence": "off" }
}
```
