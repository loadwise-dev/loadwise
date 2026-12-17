---
id: go-sql-query-in-loop
title: go-sql-query-in-loop
description: "A Go database query executes inside a loop instead of batching."
checker: performance
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

A Go database query executes inside a loop instead of batching.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

A Go `sql.DB` or ORM query executes inside a `for` loop instead of batching.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "go-sql-query-in-loop": "off" }
}
```
