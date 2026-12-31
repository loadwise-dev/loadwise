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

A stream or database connection is created without `using`, so an exception skips `Dispose()`. Variables that are returned, stored, handed to another object or disposed in a later `finally` are accepted. A direct assignment counts as storage. An assignment inside a branch or deferred callback does not.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "csharp-disposable-without-using": "off" }
}
```
