---
id: python-copy-growing-list
title: python-copy-growing-list
description: "A Python loop rebuilds a growing list with items = items + [value]."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A Python loop rebuilds a growing list with items = items + [value].

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

A list initialized to `[]` is repeatedly assigned `items = items + [value]` in a simple loop.

## How to review or fix

Use `items.append(value)` when nothing needs the earlier copies of the list.

## Example from the editor

```python
items = []
for value in values:
    items.append(value)
```

For a list with no observers depending on intermediate copies.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-copy-growing-list": "off" }
}
```
