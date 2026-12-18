---
id: command-injection
title: command-injection
description: "Request-controlled input reaches a shell command string."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

Request data reaches a command line a shell parses: `exec`, or `spawn`/`execFile`/execa with `shell` or `sh -c`. An interpolated parameter with no traced caller is contextual.

With an explicit shell program, a POSIX shell (`sh`, `bash`, `zsh`, `dash`, `ksh`) runs only the argument after `-c`; later arguments are `$0`, `$1`, ... and stay quiet. `cmd /c` (any case) and PowerShell `-Command` (`powershell`, `pwsh`; any case and any prefix such as `-c` or `-Com`) join every later argument into the command, so each of them counts.

Libraries covered: Node `child_process`, execa, shelljs `exec`, cross-spawn (`spawn`, `spawn.sync` and `spawnSync`, with `shell` or `sh -c`, the same shapes as `child_process.spawn`, also when bound as `const spawn = require('cross-spawn').spawn`), and the execa and zx `$` templates, including `require('execa').$` and `const` aliases such as `const run = $` or `const shell = $({ shell: true })`. Those templates pass each interpolated value as one quoted argument, so `` $`ls ${dir}` `` is not reported. They are reported only when a value lands in the script of `sh -c` or `bash -c` (`` $`sh -c ${script}` ``), in any argument after `cmd /c` or PowerShell `-Command`, or, for execa, when `$({ shell: true })` joins the arguments into one shell command line. zx always quotes, so its `shell` option does not count, and a zx `$` used as a global without an import is not checked.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "command-injection": "off" }
}
```
