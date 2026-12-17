---
id: angular-ngfor-missing-trackby
title: angular-ngfor-missing-trackby
description: "An *ngFor has no trackBy, so a list replaced with new objects recreates the DOM of every item."
checker: performance
group: "Source checks"
impact: low
fixable: inline
---

## What it flags

An *ngFor has no trackBy, so a list replaced with new objects recreates the DOM of every item.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-ngfor-missing-trackby": "off" }
}
```
