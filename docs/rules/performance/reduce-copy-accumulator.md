---
id: reduce-copy-accumulator
title: reduce-copy-accumulator
description: "A reduce or reduceRight callback can repeatedly copy a growing accumulator."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [loop-copy-accumulator, filter-for-existence]
---

## What it flags

The reducer builds a new array or object by copying the previous result on each update. For example, `groups.reduce((all, group) => [...all, ...group.rows], [])` copies rows from earlier groups each time. For equally sized nonempty groups, doubling the number of groups roughly quadruples the copying work.

The same cost can occur in a recursive transform over `Object.entries(input)`. Returning `{ ...acc, [key]: clean(value) }` copies all the keys already processed at that level. Returning `acc` unchanged for a skipped entry avoids a copy on that iteration.

A nonrecursive conversion can also appear by default. For example, a helper that receives each row from an outer `Object.entries` loop and returns `{ ...acc, [key]: JSON.stringify(value) }` for each field copies every earlier field. The repeated spread is the cost to address. Keep the JSON conversion.

Flagged:

```typescript
const rows = groups.reduce<string[]>((all, group) => [...all, ...group.rows], []);
```

Not flagged:

```typescript
const rows = groups.reduce<string[]>((all, group) => {
  all.push(...group.rows);
  return all;
}, []);
```

Both `reduce` and `reduceRight` can copy a growing accumulator. The rule checks each return path and reports once per call. A copy inside `if (index === 0)` can run only once when `index` is the unchanged third callback parameter. A condition on the item itself can match repeatedly, even if its type has only two possible values.

Use `--all-findings` to see lower-confidence copies in UI components and lookups over a finite set of configuration keys. Flattening variable-length arrays from a variable-length list of groups can still appear by default in UI code. Check the input before any display limit or pagination is applied.

When the reduced list is a function parameter and every call to that function in the project (outside tests) passes an array literal of at most 16 items, the finding appears only with `--all-findings`. A caller the type checker cannot resolve, more than 20 call sites, or more than 25 files that call a function by that name keeps the finding. Those files are counted across the project and the other configs described below. Calls through a function passed as a value are not seen.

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

This rule is hidden by default except when Loadwise confirms the following behavior. Each array append or object field update copies all earlier entries into a new accumulator. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check whether another part of the program observes intermediate results. For a fresh, private array, replace `[...all, item]` with `all.push(item)` and return the same array. Preserve duplicates and any branch that skips a group. If callers retain earlier versions, mutating the shared accumulator can change their results.

`reduceRight` visits items from right to left. If the original callback prepends one item with `[item, ...all]`, pushing alone reverses the output. For an initially empty array, push each item and reverse the completed array once. If the callback prepends groups of rows, preserve the order within each group as well.

Some schema projections, editor registrations and updates restricted to existing fields appear only with `--all-findings`. A small set of recognized values does not bound the number of keys. Even a field assigned `undefined` can add an enumerable property that the next spread must copy.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "reduce-copy-accumulator": "off" }
}
```
