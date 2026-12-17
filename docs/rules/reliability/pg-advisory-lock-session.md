---
id: pg-advisory-lock-session
title: pg-advisory-lock-session
description: "A PostgreSQL session can return to the pool while it holds an advisory lock."
checker: reliability
group: "Source rules"
impact: high
fixable: none
---

## What it flags

A recognizable session advisory lock in `pg.Pool.query()`, or an ordinary release of a visible local checkout that still holds a session advisory lock.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Run the protected work on one checked-out client. Unlock on that client before releasing it and discard the connection when cleanup fails. Transaction-scoped advisory locks have a separate lifetime tied to the transaction.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-advisory-lock-session": "off" }
}
```
