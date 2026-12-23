---
id: duplicate-implementation
title: duplicate-implementation
description: "Substantial functions share the same implementation."
checker: maintainability
group: "What gets checked"
impact: medium
fixable: inline
---

## What it flags

Substantial functions share a verified implementation. The report groups matching sites so a reviewer can compare their contracts before introducing a shared abstraction. JS/TS compares syntax while preserving identifiers, literals and operations. Python, Go, Java, C# and Rust compare exact body text of named functions selected by the parser. This deliberately misses reformatted or renamed copies.

In a completely scanned private JavaScript or TypeScript application, documented exercise variants read as source text can make a group contextual when at most one maintained copy remains. Loadwise checks compiler roots, imports, executable entry points and unresolved loaders before treating a variant as exercise text.

When a duplicate pair consists of a JavaScript source file and its compiler output, Loadwise can keep the finding in `--all-findings`. For example, `dist-lib/api.js` must be in the configured output directory and its source map must point back to `lib/api.js` alone. A third matching implementation still needs review.

## Inline fix

Keeps one top-level function and makes each other copy delegate to it, adding an import where needed. Applied only when every name the copies use resolves to the same binding.

An installed component can intentionally repeat its shadcn registry source. When a registry entry identifies the source and target and the files match apart from import paths, Loadwise keeps that pair in `--all-findings`. A group with two local copies still needs review.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "duplicate-implementation": "off" }
}
```

For JavaScript and TypeScript, use an integer from 1 through 8192 for `minNodes`, the minimum number of TypeScript syntax-tree nodes in each function body, including the body block. The default is 30 nodes. The three-statement minimum and analysis caps apply at every setting. A file override changes which functions in that file are eligible for a match. Other languages keep their own thresholds.

```json
{
  "rules": {
    "duplicate-implementation": { "level": "warn", "options": { "minNodes": 45 } }
  }
}
```
