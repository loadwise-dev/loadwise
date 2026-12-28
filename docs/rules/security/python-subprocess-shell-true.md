---
id: python-subprocess-shell-true
title: python-subprocess-shell-true
description: "subprocess with shell=True or os.system passes input through a shell, risking command injection."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

`subprocess` with `shell=True` or `os.system` passes input through a shell.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Pass an argument list with `shell=False`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-subprocess-shell-true": "off" }
}
```
