---
id: go-exec-command-shell
title: go-exec-command-shell
description: "exec.Command invokes a shell, which risks command injection."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

`exec.Command` or `exec.CommandContext` invokes a known shell in command mode. This includes literal paths to `sh`, `bash`, `dash`, `ash`, `zsh` and `ksh` with `-c` or combined flags ending in `c`, Windows Command Prompt with `/c` or `/k`, and PowerShell with `-Command` or `-c`. Execute the target binary directly with explicit arguments.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "go-exec-command-shell": "off" }
}
```
