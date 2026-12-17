---
id: drizzle-unfiltered-write
title: drizzle-unfiltered-write
description: "A Drizzle update or delete executes without an effective where clause."
checker: reliability
group: "Source rules"
impact: critical
fixable: inline
---

## What it flags

An executed update/delete has no effective predicate in a recognized direct chain. An intentional whole-table maintenance operation can legitimately match.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "drizzle-unfiltered-write": "off" }
}
```
