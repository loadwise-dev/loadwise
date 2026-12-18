---
id: csharp-disposable-without-using
title: csharp-disposable-without-using
description: "A C# stream, connection or other IDisposable is created without using, so an exception leaks it."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A stream or database connection is created without `using`, so an exception skips `Dispose()`. Variables that are returned, stored, handed to another object or disposed in a later `finally` are accepted.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "csharp-disposable-without-using": "off" }
}
```
