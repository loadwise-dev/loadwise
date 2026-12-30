---
id: uncaught-exception-continues
title: uncaught-exception-continues
description: "An uncaughtException handler neither exits nor rethrows, so the process keeps running in an undefined state."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A `process.on('uncaughtException', handler)` whose handler neither exits, rethrows, sets `process.exitCode` nor starts a shutdown, so the process keeps running in an unknown state. Log, shut down, then exit non-zero.

Check which function a timer actually runs. In `setTimeout(record, 100, () => process.exit(1))`, the timer passes the exit function to `record` as data. A throw inside a Promise executor also rejects that promise without rethrowing from the handler.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "uncaught-exception-continues": "off" }
}
```
