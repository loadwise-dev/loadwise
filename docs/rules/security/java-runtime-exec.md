---
id: java-runtime-exec
title: java-runtime-exec
description: "Runtime.getRuntime().exec runs an OS command and risks command injection with untrusted arguments."
checker: security
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

`Runtime.getRuntime().exec` runs an OS command.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `ProcessBuilder` with an explicit argument array.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "java-runtime-exec": "off" }
}
```
