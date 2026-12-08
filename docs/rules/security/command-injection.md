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

Libraries covered: Node `child_process`, execa, shelljs `exec`, cross-spawn (`spawn`, `spawn.sync` and `spawnSync`, with `shell` or `sh -c`, the same shapes as `child_process.spawn`), and the execa and zx `$` templates. Those templates pass each interpolated value as one quoted argument, so `` $`ls ${dir}` `` is not reported. They are reported only when a value lands in the script of `sh -c`, `bash -c` or `cmd /c` (`` $`sh -c ${script}` ``), or, for execa, when `$({ shell: true })` joins the arguments into one shell command line. zx always quotes, so its `shell` option does not count, and a zx `$` used as a global without an import is not checked.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "command-injection": "off" }
}
```
