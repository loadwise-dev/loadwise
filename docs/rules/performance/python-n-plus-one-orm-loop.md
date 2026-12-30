---
id: python-n-plus-one-orm-loop
title: python-n-plus-one-orm-loop
description: "An ORM query executes inside a Python loop instead of using eager loading or batching."
checker: performance
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

An ORM query executes inside a Python loop instead of using eager loading or batching.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

A call such as `session.query(User)` can build a lazy query. Check when the code evaluates it. If each iteration reaches the database, consider eager loading or batching.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-n-plus-one-orm-loop": "off" }
}
```
