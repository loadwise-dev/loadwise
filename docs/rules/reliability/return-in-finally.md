---
id: return-in-finally
title: return-in-finally
description: "Returning from finally can replace a pending return value or suppress a thrown error."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

A return in `finally` can replace an earlier return value or suppress a thrown error.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Keep cleanup in `finally` and return from `try`, `catch`, or after the statement.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "return-in-finally": "off" }
}
```
