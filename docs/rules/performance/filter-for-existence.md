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

Flagged:

```typescript
const hasAdmin = users.filter((user) => user.role === 'admin').length > 0;
```

Not flagged:

```typescript
const hasAdmin = users.some((user) => user.role === 'admin');
```

Only callbacks whose body is a simple test are reported: comparisons, `!`, `&&` and `||` over names, literals, property reads and the built-in array or string `includes`. A callback that calls a function, reads a getter or changes state is left alone, because `some()` would run it fewer times.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Replace `filter(p).length > 0` with `some(p)`, and a test for no match such as `filter(p).length === 0` with `!some(p)`. `some()` stops at the first match and builds no array. Check that the callback does not rely on running for every element.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "filter-for-existence": "off" }
}
```
