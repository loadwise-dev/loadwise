---
id: invalid-typeof-comparison
title: invalid-typeof-comparison
description: "A typeof result is compared to a string it never returns, so the comparison has a constant outcome."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

For example, `typeof value === 'strnig'` is always false and `typeof value !== 'strnig'` is always true. The rule also flags an impossible case in a `switch (typeof value)`. Loadwise reports these comparisons only in JavaScript the compiler does not check. Review the suggested spelling correction because it changes which branch runs.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "invalid-typeof-comparison": "off" }
}
```
