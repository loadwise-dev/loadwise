---
id: array-shift-in-fifo-drain
title: array-shift-in-fifo-drain
description: "A FIFO drain repeatedly removes the first array element."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A while loop calls `shift()` on the array whose length controls the loop. Moving the remaining indexed elements after each front removal can be expensive for large arrays. The finding appears with `--all-findings`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Measure representative queue sizes in your runtime. An alternate queue or head index can change what aliases observe and how long removed values stay reachable.
