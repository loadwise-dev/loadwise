---
id: pg-listen-session
title: pg-listen-session
description: "A PostgreSQL listener connection can return to the pool while it is still subscribed."
checker: reliability
group: "Source rules"
impact: high
fixable: none
---

## What it flags

`LISTEN` through `pg.Pool.query()` or an ordinary release of a visible local checkout that is still subscribed. PostgreSQL registers the connection that executes `LISTEN`, and notifications are delivered to that connection.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Retain one checked-out client for the listener's lifetime. Unsubscribe on that client before handing it back to the pool. Discard the connection when cleanup fails. Publishing with `NOTIFY` works through a transient checkout.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-listen-session": "off" }
}
```
