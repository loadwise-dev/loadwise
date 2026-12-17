---
id: assignment-in-condition
title: assignment-in-condition
description: "A condition assigns with = where a comparison was probably meant."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

A condition uses `=` where `===` was probably meant, so it overwrites the variable and tests the assigned value. This includes ternary conditions such as `(value = expected) ? first : second`. Doubled parentheses, assignments from calls and loop conditions that read and assign are accepted.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "assignment-in-condition": "off" }
}
```
