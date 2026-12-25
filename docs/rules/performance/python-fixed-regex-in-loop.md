---
id: python-fixed-regex-in-loop
title: python-fixed-regex-in-loop
description: "A Python loop repeatedly looks up a fixed pattern in the re.compile cache."
checker: performance
group: "Polyglot source checks"
impact: low
fixable: manual
---

## What it flags

A Python loop repeatedly looks up a fixed pattern in the re.compile cache.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

`re.compile("pattern")` with a string literal inside a `for` or `while` loop, in a module that imports `re`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-fixed-regex-in-loop": "off" }
}
```
