---
id: index-unusable-pattern
title: index-unusable-pattern
description: "A predicate such as a leading-wildcard LIKE cannot use an ordinary index."
checker: performance
group: "Schema-aware index checks"
impact: high
fixable: inline
---

## What it flags

A predicate such as a leading-wildcard `LIKE` cannot use an ordinary index.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-unusable-pattern": "off" }
}
```
