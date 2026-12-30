---
id: numeric-array-default-sort
title: numeric-array-default-sort
description: "An array of numbers is sorted without a comparator."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

Calling `sort()` or `toSorted()` on a numeric array without a comparator orders its numbers as strings. For example, `10` sorts before `2`. The finding appears with `--all-findings`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The suggested edit adds an ascending numeric comparator, `(a, b) => a - b`. It requires review because the intended order may be descending or lexicographic. Decide where `NaN` belongs if it can appear. Numeric typed arrays already sort numerically by default.
