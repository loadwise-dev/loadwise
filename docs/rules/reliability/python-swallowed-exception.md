---
id: python-swallowed-exception
title: python-swallowed-exception
description: "A Python except block only passes, so the failure is dropped silently."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

`except Exception` or `except BaseException` (alone or in a tuple) whose body is only `pass` or `...` makes every failure disappear.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Narrow types such as `FileNotFoundError` or `KeyError` with `pass` are accepted as deliberate.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-swallowed-exception": "off" }
}
```
