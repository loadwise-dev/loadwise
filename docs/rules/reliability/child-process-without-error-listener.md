---
id: child-process-without-error-listener
title: child-process-without-error-listener
description: "A child process can fail to start before emitting exit. Handle its failure through an error listener or an exec callback."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A `spawn()` or `fork()` child process (or an `exec`/`execFile` call with no callback) from `child_process` never gets a `child.on('error', ...)` listener and is not passed to other code. An unhandled spawn or fork error can crash the parent. Node installs an internal error listener for `exec` and `execFile`. A failed launch can skip the exit event, leaving code that waits only for exit unsettled. A later `exec` or `execFile` argument counts as the callback if it is a function or has a callable type. An argument array or a callback that may be undefined does not suffice. The checker conservatively treats references typed `any` or `unknown` as possible callbacks.

cross-spawn's `spawn` returns the same `ChildProcess`, so it is checked like `child_process.spawn`; its `sync`/`spawnSync` calls are not. execa and zx are left out because their processes are promises that reject on a failed spawn, and shelljs because its `exec` is synchronous or takes a callback.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add the listener, or wait with `events.once(child, 'exit')`, which rejects on `'error'`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "child-process-without-error-listener": "off" }
}
```
