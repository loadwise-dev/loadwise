---
id: high-branch-complexity
title: high-branch-complexity
description: "A function scores at least 15 by default or exceeds the configured maxComplexity limit."
checker: maintainability
group: "What gets checked"
impact: medium
fixable: inline
---

## What it flags

A JS/TS function has a weighted branch complexity score of at least 15 by default. With `maxComplexity` set, only scores above that limit are reported.

The score starts at one and adds one for each conditional, loop, switch, catch or ternary. A flat switch counts once.

A simple guard is an `if` at the top of the body, without `else`, that only returns, throws, continues or breaks. When most decisions are simple guards, up to 12 of them count half. So a function made only of guards is reported from 20 guards. The reported score is still the plain count.

## How to review or fix

Split the function, or move branches into helper functions.

## Inline fix

Combines nested conditional expressions with the same literal success label while preserving short-circuit order. Other fixes merge nested `if`s, join adjacent same-exit `if`s with `||`, turn `x ? true : false` into `Boolean(x)`, and `if (!x) x = value` into `x ||= value`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "high-branch-complexity": "off" }
}
```

For JavaScript and TypeScript files, an object with a `level` and `options` sets the rule's threshold. It takes a `maxComplexity` option, a positive integer. The rule then reports a function whose weighted score is above `maxComplexity`. Without the option, it reports from a weighted score of 15.

```json
{
  "rules": {
    "high-branch-complexity": { "level": "warn", "options": { "maxComplexity": 20 } }
  }
}
```

`level` is required: `"warn"` reports findings without changing the exit code. An `overrides` entry can set different options for the files it matches, and its options win over the top-level ones.
