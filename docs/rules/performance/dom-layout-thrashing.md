---
id: dom-layout-thrashing
title: dom-layout-thrashing
description: "A loop reads layout metrics and mutates DOM styles or classes, forcing a reflow on each iteration."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A loop reads layout metrics and mutates DOM styles or classes, forcing a reflow on each iteration.

A `forEach` callback over an array or `NodeList` counts as a loop body. An async callback runs once per element only up to its first `await`, so only the statements before the first one that may wait are checked.

For a binary search that writes a text prefix, measures that same element and uses the measurement to shrink the search interval, the finding is marked lower confidence. Review whether an off-DOM measurement can preserve the result. In this pattern, the next prefix depends on the current measurement.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dom-layout-thrashing": "off" }
}
```
