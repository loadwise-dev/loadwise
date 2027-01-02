---
id: dom-layout-thrashing
title: dom-layout-thrashing
description: "Mixing DOM layout reads and style or class changes in a loop can cause repeated synchronous reflows."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A loop reads layout metrics and changes DOM styles or classes. Reading dimensions after a layout change can force the browser to recalculate layout before it continues.

For example, a `for (const card of cards)` loop can set `card.style.left` and immediately read `card.offsetWidth`. Batch measurements before writes only when they do not depend on the new styles.

A `forEach` callback over an array or `NodeList` counts as a loop body. An async callback runs once per element only up to its first `await`, so only the statements before the first one that may wait are checked.

For a binary search that writes a text prefix, measures that same element and uses the measurement to shrink the search interval, the finding is marked lower confidence. Review whether an off-DOM measurement can preserve the result. In this pattern, the next prefix depends on the current measurement.

This rule is hidden by default except when Loadwise confirms the following behavior. Each loop iteration writes a positioning or sizing style on the current element, then immediately reads its dimensions. This can force synchronous layout. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dom-layout-thrashing": "off" }
}
```
