---
id: query-runner-not-released
title: query-runner-not-released
description: "A TypeORM QueryRunner is not released in a finally block, so an error leaks its pooled connection."
checker: reliability
group: "Source rules"
impact: critical
fixable: inline
---

## What it flags

A TypeORM `createQueryRunner()` is not released in `finally`, so an early return or failed transaction keeps the pooled connection. A query runner released only in a `catch` block gets its own message, because the success path never releases it.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Confirm no caller releases it, then call `release()` in `finally`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "query-runner-not-released": "off" }
}
```
