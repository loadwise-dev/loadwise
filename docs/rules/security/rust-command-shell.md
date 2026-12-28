---
id: rust-command-shell
title: rust-command-shell
description: "Command::new(\"sh\") or Command::new(\"bash\") spawns a shell and risks command injection."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

`Command::new("sh")` or `Command::new("bash")` selects a shell. The rule also recognizes a literal shell path paired with command mode in an immediate `.arg()` or `.args()` call, including Windows Command Prompt and PowerShell. Invoke the target executable directly with `.arg()`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "rust-command-shell": "off" }
}
```
