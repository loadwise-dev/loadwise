---
id: filter-for-existence
title: filter-for-existence
description: "filter(...).length is used only to test whether any element matches."
checker: performance
group: "Source checks"
impact: low
fixable: inline
related: [reduce-copy-accumulator, loop-copy-accumulator]
---

## What it flags

A `filter(...).length` that only answers whether any element matches. `filter` visits every element and builds an array of all matches, which the code then throws away. The rule reports the length compared with `0` or `1` (`> 0`, `!== 0`, `>= 1`, `=== 0`, `< 1` and the mirrored forms) and the length used directly as a condition, such as `if (items.filter(p).length)`, `!items.filter(p).length` or `Boolean(items.filter(p).length)`.

Flagged by default

```typescript
type Group = { users: { role: string }[] };

function hasAdmin(groups: Group[]) {
  return groups.some((group) => group.users.filter((user) => user.role === 'admin').length > 0);
}
```

Equivalent check that stops at the first match

```typescript
function hasAdmin(groups: Group[]) {
  return groups.some((group) => group.users.some((user) => user.role === 'admin'));
}
```

The rule recognizes simple tests using comparisons, `!`, `&&` and `||` over names, literals, property reads and the built-in array or string `includes`. It also recognizes `values.filter(Boolean).length > 0` when `Boolean` resolves to the built-in. Use `values.some(Boolean)` to stop at the first truthy value.

A callback that calls another function, reads a getter or changes state is left alone because `some()` would run it fewer times.

This rule is hidden by default except when Loadwise confirms the following behavior. An array callback filters a child array or repeatedly filters another input array by the current record's key only to check for a match. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Replace `filter(p).length > 0` with `some(p)`, and a test for no match such as `filter(p).length === 0` with `!some(p)`. `some()` stops at the first match and builds no array. Check that the callback does not rely on running for every element.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "filter-for-existence": "off" }
}
```
