---
id: pg-unreleased-checkout
title: pg-unreleased-checkout
description: "A chained pool checkout loses the client, so it is never released."
checker: performance
group: "Source checks"
impact: critical
fixable: inline
related: [pool-created-per-request-or-item]
---

## What it flags

A chained node-postgres pool checkout loses the client reference after calling `query()`, so the client cannot be released. Loadwise offers a `pool.query()` rewrite only for a fixed, session-independent statement such as `SELECT 1`. For session-bound work, keep the same checked-out client through the operation and its cleanup. Release a clean client in `finally` and discard it if cleanup fails.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-unreleased-checkout": "off" }
}
```
