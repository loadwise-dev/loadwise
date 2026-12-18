---
id: unbounded-module-cache
title: unbounded-module-cache
description: "A long-lived cache accepts dynamic keys without an apparent bound or eviction."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A module-level or singleton-service `Map`, `Set` or object is filled by dynamic key inside functions and never deleted from, cleared or size-checked. The key space may still be small.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unbounded-module-cache": "off" }
}
```
