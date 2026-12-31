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

This rule is hidden by default except when Loadwise confirms the following behavior. This component passes a new value object to a provider around the children it receives, even on renders where nothing the value is built from has changed. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-context-value-recreated": "off" }
}
```
