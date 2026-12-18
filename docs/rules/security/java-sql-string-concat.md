---
id: java-sql-string-concat
title: java-sql-string-concat
description: "A SQL query built by string concatenation risks SQL injection."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

A SQL query is built by string concatenation.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `PreparedStatement` with bound parameters.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "java-sql-string-concat": "off" }
}
```
