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

This rule is hidden by default except when Loadwise confirms the following behavior. An effect fetches a URL that depends on a changing input and writes the JSON result to React state without cleanup. An earlier response can overwrite a later result. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-fetch-in-effect-no-abort": "off" }
}
```
