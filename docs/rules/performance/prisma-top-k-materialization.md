---
id: prisma-top-k-materialization
title: prisma-top-k-materialization
description: "A Prisma query loads an unbounded result that JavaScript sorts to keep the top rows."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [pg-top-k-materialization]
---

## What it flags

Sorting an unbounded result with a numeric comparator to keep the top rows.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The suggested edit requires review. Confirm which rows should win a tie at the cutoff and include a stable tie-breaker in the database ordering before applying a limit.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-top-k-materialization": "off" }
}
```
