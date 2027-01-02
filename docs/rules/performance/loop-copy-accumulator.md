---
id: loop-copy-accumulator
title: loop-copy-accumulator
description: "A loop copies its growing result on every iteration."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [reduce-copy-accumulator, filter-for-existence]
---

## What it flags

A loop that reassigns its result to a copy of itself on every iteration, such as `result = [...result, item]`, `result = result.concat(items)` or `byId = { ...byId, [key]: value }`. Each copy grows with the result, so the total work grows with the square of the item count.

Flagged:

```typescript
let ids: string[] = [];
for (const order of orders) {
  ids = [...ids, order.id];
}
```

Not flagged:

```typescript
const ids: string[] = [];
for (const order of orders) ids.push(order.id);
```

This rule is hidden by default except when Loadwise confirms the following behavior. A loop maps a child array from each record and uses concat() to copy all previously accumulated items into a new array. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check whether anything else keeps or reads an earlier version of the result. If not, build one fresh array with `push` or one fresh object with `result[key] = value`. A loop over a literal list is marked lower confidence when its fresh, immediately seeded accumulator and every appended item have a proven small bound.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "loop-copy-accumulator": "off" }
}
```
