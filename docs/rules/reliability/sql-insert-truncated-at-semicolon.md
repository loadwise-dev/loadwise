---
id: sql-insert-truncated-at-semicolon
title: sql-insert-truncated-at-semicolon
description: "A SQL dump parser ends INSERT values at a semicolon inside quoted text."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

An INSERT dump parser ends its captured values at the next semicolon, which can occur inside quoted data.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use a parser for the dump dialect and test a quoted semicolon.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sql-insert-truncated-at-semicolon": "off" }
}
```
