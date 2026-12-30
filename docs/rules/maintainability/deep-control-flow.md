---
id: deep-control-flow
title: deep-control-flow
description: "Control structures are nested four levels deep."
checker: maintainability
group: "What gets checked"
impact: low
fixable: inline
---

## What it flags

Four nested control structures. JS/TS reports the deepest site in each function. The other parsers report threshold crossings in supported conditional and loop bodies. Independent function scopes start fresh.

At the default JavaScript and TypeScript depth limit, a nested loop can already use a guard effectively. For example, if its only branch skips an item with `continue` and the next statement appends unchanged values to a local array the function returns, the finding is contextual. Use `--all-findings` to see it. An explicit depth limit still applies.

## Inline fix

Lifts the deepest branch one level with a guard clause, a merged nested `if`, or by dropping an `else` after a branch that exits.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "deep-control-flow": "off" }
}
```

For JavaScript and TypeScript files, an object with a `level` and `options` sets the rule's threshold. It takes a `maxDepth` option, a positive integer. The rule then reports control flow nested more than `maxDepth` levels deep. Without the option, it reports from four nested levels, the same as `maxDepth: 3`. Other languages keep the built-in threshold.

```json
{
  "rules": {
    "deep-control-flow": { "level": "warn", "options": { "maxDepth": 5 } }
  }
}
```

`level` is required: `"warn"` reports findings without changing the exit code. An `overrides` entry can set different options for the files it matches, and its options win over the top-level ones.
