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

Repeated linear lookups or rebuilt indexes.

A lookup like `records.find(({ id }) => id === row.id)` inside a loop compares the same field on both sides. Loadwise can flag it for manual review. Before building an index, check what should happen if two records have the same ID. A plain `Map` assignment keeps the last record, while `find` returns the first.

When the lookup array and the iteration input are separate parameters of the same function, a configuration-like name does not by itself make the lookup contextual.

A route lookup receives contextual advice when an unchanged `routeStrategies` or `strategiesForRoute` list selects a keyed entry from a same-file `const strategies = {}` registry in a conditional with an empty-array fallback. The registry can grow through registrations, so review workloads where it does. Parameters, database reads, and opaque factories do not receive this classification.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Reuse a Set or Map if inputs are stable and enough lookups justify construction. Preserve first-match semantics with duplicate keys.

A search repeated over a small fixed set of keys, such as an array literal or a list that every caller of a non-exported function fills with a literal, is contextual because the work stays linear. When the loop walks database query rows or request input and the searched list is itself a large collection, the finding carries `confidence: "confirmed"`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "array-repeated-find": "off" }
}
```
