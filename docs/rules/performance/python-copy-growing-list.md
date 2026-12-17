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

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

A list initialized to `[]` is repeatedly assigned `items = items + [value]` in a simple loop.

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
