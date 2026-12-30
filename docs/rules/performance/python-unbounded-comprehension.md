---
id: python-unbounded-comprehension
title: python-unbounded-comprehension
description: "A list comprehension passed to sum(), any(), all(), min() or max() builds the whole list first."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A synchronous list comprehension passed directly to the built-in `sum()`, `any()`, `all()`, `min()` or `max()` builds the whole list first. Consider a generator if lazy evaluation preserves the result and any side effects. For example, `any()` and `all()` can stop before processing every item. The rule skips comprehensions with `await` or `async for`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

`sum([x for x in values])` is reported; `sum(x for x in values)` is not.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-unbounded-comprehension": "off" }
}
```
