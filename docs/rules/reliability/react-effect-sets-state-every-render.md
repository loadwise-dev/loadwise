---
id: react-effect-sets-state-every-render
title: react-effect-sets-state-every-render
description: "An effect with no dependency array sets state to a new value on every run, so the component re-renders forever."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A `useEffect` or `useLayoutEffect` with no dependency array sets state to a new object, array or computed value on every run, so the component re-renders without end. A setter given its own state shifted by a number, such as `setCount(count + 1)`, is reported too. Setting a constant such as `true` is not reported, because React bails out when the value is unchanged.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-effect-sets-state-every-render": "off" }
}
```
