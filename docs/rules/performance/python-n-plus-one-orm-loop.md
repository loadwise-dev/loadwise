---
id: python-n-plus-one-orm-loop
title: python-n-plus-one-orm-loop
description: "An ORM query executes inside a Python loop instead of using eager loading or batching."
checker: performance
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

An ORM query executes inside a Python loop instead of using eager loading or batching.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

An ORM query executes inside a Python `for` loop instead of eager loading or batching.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-n-plus-one-orm-loop": "off" }
}
```
