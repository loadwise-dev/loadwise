---
id: serial-awaits-in-literal
title: serial-awaits-in-literal
description: "An array or object literal awaits two or more independent values one after another."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

An array or object awaits multiple values in order. The `Promise.all` edit requires review for shared resources, concurrency limits and failure ordering.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "serial-awaits-in-literal": "off" }
}
```
