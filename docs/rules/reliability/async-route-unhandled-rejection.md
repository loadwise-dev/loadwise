---
id: async-route-unhandled-rejection
title: async-route-unhandled-rejection
description: "An Express 4 async route handler has no error handling, so a rejection never reaches the error middleware."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

An async Express 4 route handler awaits outside a try/catch and takes no `next`, so a rejection skips the error middleware and the request hangs. Silent on Express 5 and with express-async-errors, express-async-handler or a wrapping call; an unknown Express version is contextual.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Fix (review): wrap the body in try/catch and pass the error to `next`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "async-route-unhandled-rejection": "off" }
}
```
