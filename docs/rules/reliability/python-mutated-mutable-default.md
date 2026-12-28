---
id: python-mutated-mutable-default
title: python-mutated-mutable-default
description: "A function directly mutates an object shared as a default argument between calls."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A default list, dictionary or set is allocated when Python defines the function. A direct mutation in the function body updates the same object for later calls that omit the argument. Use per-call initialization where appropriate. Review whether shared caching is intentional and preserve distinct behavior for an explicit None argument.

A parameter named as a deliberate cache is not reported: `memo`, `_memo`, `cache`, `_cache`, or a name starting with `memo_` or ending in `_cache`, as in `def fib(n, memo={})`. Other names, such as `seen` or `visited`, are still reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).
