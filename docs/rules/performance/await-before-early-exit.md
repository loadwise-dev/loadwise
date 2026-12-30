---
id: await-before-early-exit
title: await-before-early-exit
description: "An awaited read runs before a guard that returns or throws without using its result."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: inline
---

## What it flags

An awaited ORM or HTTP read is followed directly by an `if` that returns or throws without using the result, so a request the guard rejects still pays the round trip. The check skips writes and `OrThrow` reads. For `fetch`, it checks the method inherited from a `Request` input, even when the outer options only change caching. The fix moves the guard above the await only when it has no calls and reads only parameters and earlier constants.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "await-before-early-exit": "off" }
}
```
