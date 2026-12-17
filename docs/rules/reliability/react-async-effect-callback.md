---
id: react-async-effect-callback
title: react-async-effect-callback
description: "An async function is passed to useEffect, so its promise is treated as the cleanup function and its errors go unhandled."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

`useEffect(async () => ...)`: the promise the callback returns is treated as the cleanup function, so React warns, nothing is cleaned up and a rejection is unhandled.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Declare an async function inside the effect and call it.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-async-effect-callback": "off" }
}
```
