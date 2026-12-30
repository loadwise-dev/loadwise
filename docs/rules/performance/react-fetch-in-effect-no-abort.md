---
id: react-fetch-in-effect-no-abort
title: react-fetch-in-effect-no-abort
description: "A fetch in an effect has no AbortController or cleanup, so dependency changes can race and apply stale results."
checker: performance
group: "Source checks"
impact: low
fixable: inline
---

## What it flags

A fetch in an effect has no AbortController or cleanup, so dependency changes can race and apply stale results.

The check follows `method` and `signal` through nested `Request` inputs and local constants. An outer `method` can override an inherited write. `signal: null` clears an inherited signal, while `signal: undefined` preserves it. For a write such as `POST`, verify whether repeating the request is intentional and guard stale state updates. Cancelling a write can interfere with an operation the user already requested.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-fetch-in-effect-no-abort": "off" }
}
```
