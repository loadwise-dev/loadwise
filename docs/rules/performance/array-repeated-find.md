---
id: array-repeated-find
title: array-repeated-find
description: "An array is searched with find or findIndex repeatedly where a Map lookup would do."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [rebuild-lookup-in-loop, array-repeated-membership]
---

## What it flags

A `find` or `findIndex` that runs inside a loop, so the same array is searched again for every item.

A lookup such as `records.find(({ id }) => id === row.id)` can usually be replaced by a `Map` built once. Check what should happen when two records share an ID: a plain `Map` assignment keeps the last one, while `find` returns the first.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Reuse a Set or Map if inputs are stable and enough lookups justify construction. Preserve first-match semantics with duplicate keys.

The rule marks two control-flow patterns for contextual review. A loop that immediately returns the first matching candidate may perform very few searches. A list computed solely to describe a thrown error may rarely be built. Check how often the code runs and how many searches it performs before adding an index. A search used to decide whether to throw still runs on successful input.

A search over a small fixed set of keys, such as an array literal, is marked lower confidence because the work stays small. When the loop walks database rows or request input and the searched list is also large, the finding carries `confidence: "confirmed"`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "array-repeated-find": "off" }
}
```
