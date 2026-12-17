---
id: python-unbounded-comprehension
title: python-unbounded-comprehension
description: "A Python list comprehension materializes an unbounded collection in memory."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A Python list comprehension materializes an unbounded collection in memory.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

A Python list comprehension materializes an unbounded collection in memory.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-unbounded-comprehension": "off" }
}
```
