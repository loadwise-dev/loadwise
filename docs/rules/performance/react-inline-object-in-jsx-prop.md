---
id: react-inline-object-in-jsx-prop
title: react-inline-object-in-jsx-prop
description: "An inline object, array or function is passed to a memo() component, creating a new reference each render and defeating the memo."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

An inline object literal, array literal or function is passed as a prop to a component wrapped in `memo()`. Each render creates a new reference, so the shallow prop comparison fails and the child re-renders anyway. Hoist static values to module scope, or memoise them with `useMemo` and callbacks with `useCallback`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-inline-object-in-jsx-prop": "off" }
}
```
