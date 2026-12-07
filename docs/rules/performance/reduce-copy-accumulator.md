---
id: reduce-copy-accumulator
title: reduce-copy-accumulator
description: "A reduce callback copies its growing accumulator on every step."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [loop-copy-accumulator, filter-for-existence]
---

## What it flags

Copying a growing result or allocating a filtered array for a boolean test.

When the reduced list is a function parameter and every call to that function in the project (outside tests) passes an array literal of at most 16 items, the finding appears only with `--include-contextual`. A caller the type checker cannot resolve, more than 20 call sites, or a name defined in more than 25 files keeps the finding. Calls through a function passed as a value are not seen.

The caller search also covers every other `tsconfig.json` and `jsconfig.json` in the repository (up to the Git top level, skipping folders such as `node_modules`, `dist` and `build`), so callers that another config compiles count too. In JavaScript, a call through `const { fn } = require('./module')` counts when the type checker resolves `fn` to the function, or when the binding keeps the function's name and the relative path resolves to the file that declares it. A rename of the function name anywhere in the project or those configs keeps the finding, because calls through the new name are not seen. Renames are found by matching source text: a default export, `fn as other`, `const { fn: other } = require(...)` (also with a quoted or computed key), `const other = require(...).fn` or `require(...)['fn']`, `exports.other = fn` and `module.exports = { other: fn }`.

## How to review or fix

Consider a private accumulator or a short-circuiting predicate.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "reduce-copy-accumulator": "off" }
}
```
