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

This rule is hidden by default except when Loadwise confirms the following behavior. The uncaughtException handler at most logs, so the process keeps running in a state the failed code may have left broken. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "uncaught-exception-continues": "off" }
}
```
