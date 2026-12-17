---
id: discarded-error-result
title: discarded-error-result
description: "A call discards a typed Either or Result that can carry a failure as a value."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A call discards a typed `fp-ts` `Either` or `neverthrow` `Result`. This includes async calls, standalone `await` and explicit `void`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check the failure branch or return the result to a caller that handles it.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "discarded-error-result": "off" }
}
```
