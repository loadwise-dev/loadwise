---
id: python-blocking-sleep-in-async
title: python-blocking-sleep-in-async
description: "A blocking time.sleep call runs inside a Python async def function."
checker: performance
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

A blocking time.sleep call runs inside a Python async def function.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

`time.sleep(...)` inside an `async def` function, in a module that imports `time`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-blocking-sleep-in-async": "off" }
}
```
