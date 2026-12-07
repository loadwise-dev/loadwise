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

When the reduced list is a function parameter and every call to that function in the project (outside tests) passes an array literal of at most 16 items, the finding appears only with `--include-contextual`. A caller the type checker cannot resolve, more than 20 call sites, or more than 25 files that call a function by that name keeps the finding. Those files are counted across the project and the other configs described below. Calls through a function passed as a value are not seen.

The caller search also covers every other `tsconfig.json` and `jsconfig.json` in the repository, so callers that another config compiles count too. The search runs down from the Git top level. Without Git, it starts at the outermost workspace root (a folder with `pnpm-workspace.yaml`, `lerna.json` or a `package.json` with `workspaces`), or else at the config's own folder. Folders such as `node_modules`, `dist` and `build` are skipped.

A call through `const { fn } = require('./module')` counts when the type checker resolves `fn` to the function, or when the binding keeps the function's name and the relative path resolves to the file that declares it.

A rename of the function name in any non-test source file of the project or those configs keeps the finding, because calls through the new name are not seen. Renames are found by matching source text for these forms, so some lines that keep the name count too:

- a default export, or `fn as other`
- `const { fn: other } = require(...)`, also with a quoted or computed key
- `exports.<any name> = fn`, which includes `exports.fn = fn` and `module.exports.fn = fn`
- `module.exports = { <any key>: fn }`, which includes `{ fn: fn }`
- a `const`, `let` or `var` with another name whose value reads `.fn` or `['fn']` from any expression without calling it, such as `const other = require(...).fn` or `const other = api.fn`
- a direct alias `const other = fn` (or `let`/`var`, with an optional type annotation, after other declarators, or followed by a comment), whose whole value is the bare name; a call such as `const other = fn(...)` does not count, nor does a next line that starts with `(`, `.` or an operator

Other forms, such as `const other = fn.bind(this)`, are not checked.

## How to review or fix

Consider a private accumulator or a short-circuiting predicate.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "reduce-copy-accumulator": "off" }
}
```
