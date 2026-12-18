---
id: repeated-workbook-decode
title: repeated-workbook-decode
description: "A workflow decodes the same input with ExcelJS more than once."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: inline
---

## What it flags

Sibling awaits pass the same input to ExcelJS workbook decoding directly or through same-file private methods or functions.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Share a parsed workbook when its readers can safely use the same state.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "repeated-workbook-decode": "off" }
}
```
