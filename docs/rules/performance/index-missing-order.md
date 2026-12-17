---
id: index-missing-order
title: index-missing-order
description: "A query orders by columns that no index serves in that order."
checker: performance
group: "Schema-aware index checks"
impact: medium
fixable: inline
---

## What it flags

A query orders by columns no index can serve in that order.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-missing-order": "off" }
}
```
