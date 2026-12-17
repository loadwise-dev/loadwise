---
id: array-repeated-membership
title: array-repeated-membership
description: "An array is tested with includes or indexOf repeatedly where a Set would do."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [rebuild-lookup-in-loop, array-repeated-find]
---

## What it flags

An array searched with `includes` or `indexOf` inside a loop or array callback. Each call scans the array again, so the work grows with the item count times the array length.

The default scan reports the lookup when the array's size follows the data: a database read, a request payload such as `req.body` or `req.query`, or text split or parsed at run time. When Loadwise cannot tell how large the array is, the finding is contextual and appears only with `--all-findings`. A list named like small configuration (`roles`, `options`, `columns` and similar) is contextual too, unless it comes from one of those data sources.

Flagged by default:

```typescript
const allowedIds = idList.split(',');
const visible = rows.filter((row) => allowedIds.includes(row.id));
```

The same `filter` over an `allowedIds: string[]` parameter is contextual, because its size is unknown.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Reuse a Set or Map if inputs are stable and enough lookups justify construction. Preserve first-match semantics with duplicate keys.

## Example from the editor

```typescript
const allowed = new Set(allowedIds);
const visible = rows.filter(row => allowed.has(row.id));
```

Build the set once while allowedIds is stable.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "array-repeated-membership": "off" }
}
```
