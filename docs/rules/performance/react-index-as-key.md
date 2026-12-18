---
id: react-index-as-key
title: react-index-as-key
description: "A list item uses the map index as its React key, which breaks reconciliation when items are inserted or reordered."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A list item uses the map index as its React key, which breaks reconciliation when items are inserted or reordered.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-index-as-key": "off" }
}
```
