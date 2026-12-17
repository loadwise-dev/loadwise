---
id: drizzle-write-preflight
title: drizzle-write-preflight
description: "A separate existence check before a Drizzle write can race with another request."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

An existence check immediately precedes a write on the same key.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Review the database constraint or affected-row count alongside the intended error response when requests race.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "drizzle-write-preflight": "off" }
}
```
