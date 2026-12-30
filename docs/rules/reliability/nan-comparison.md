---
id: nan-comparison
title: nan-comparison
description: "A value is compared to NaN with an equality operator, which is never true."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

Equality with `NaN` always returns false, and inequality always returns true. Loadwise checks `Number.NaN` and `globalThis.NaN` in TypeScript and JavaScript. It checks bare `NaN` in unchecked JavaScript because TypeScript already diagnoses that comparison in checked files.

Use `Number.isNaN(value)` to test for the value itself. Review any suggested edit because it changes which branch runs.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "nan-comparison": "off" }
}
```
