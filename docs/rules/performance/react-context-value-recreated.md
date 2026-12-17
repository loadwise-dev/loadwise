---
id: react-context-value-recreated
title: react-context-value-recreated
description: "An inline object or array literal in Context.Provider value creates a new reference on every render."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

An inline object or array literal in `<*.Provider value={...}>` creates a new reference on every render without `useMemo`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-context-value-recreated": "off" }
}
```
