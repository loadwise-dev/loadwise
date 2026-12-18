---
id: known-reads-awaited-serially
title: known-reads-awaited-serially
description: "Two independent reads from a configured parallelReads group are awaited one after the other."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: inline
---

## What it flags

Two adjacent awaited reads come from a project-configured `parallelReads` group and the second call is independent of the first result in a supported straight-line shape.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "known-reads-awaited-serially": "off" }
}
```
