---
id: numeric-sort-for-extreme
title: numeric-sort-for-extreme
description: "A numeric sort is used only to read the smallest or largest value."
checker: performance
group: "Async work and sorting"
impact: low
fixable: inline
---

## What it flags

A numeric sort of a copy (`[...values].sort(...)`) or a `toSorted(...)` call whose first or last value is read straight from the call, such as `[...values].sort((a, b) => a - b)[0]` or `values.toSorted((a, b) => a - b).at(-1)`. One pass over the array finds that value without sorting. A sorted result saved in a variable first is not reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The suggested edit requires review. Confirm that every array slot holds a number and that no value is NaN before replacing the sort with a reduction. For example, a hole in the first slot can make the reduction return undefined even when the sorted copy starts with a number.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "numeric-sort-for-extreme": "off" }
}
```
