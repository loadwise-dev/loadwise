---
id: var-declaration
title: var-declaration
description: "A var declaration in a module or TypeScript file, where let or const would be block-scoped."
checker: maintainability
group: "What gets checked"
impact: low
fixable: inline
---

## What it flags

A `var` declaration, including `for (var ...)`, in an ES module (a file with `import` or `export`), a `.mjs`, `.cjs`, `.mts` or `.cts` file, or inside a function in any TypeScript file. `var` is function-scoped and hoisted, so the name leaks out of its block and loop and can be read before it is assigned. Each declaration list is reported once.

It stays quiet for `declare var` and `declare global { var ... }`, which describe globals; for top-level `var` in a TypeScript script that is not a module, where the name is a global other scripts may read; for plain `.js` scripts that are not modules, which may target older runtimes; for a top-level `var` in a test, which `vi.mock` and `jest.mock` factories rely on being hoisted; for lines where ESLint's `no-var` is switched off, including a file-wide `/* eslint-disable */` over copied code; for lines over 300 characters, which are minified or obfuscated; and for declaration files, build output such as `dist-js/`, bundled libraries, generated and vendored code.

A finding is only shown with `--all-findings` when the project's ESLint config turns `no-var` off for the file. The config itself has to say so: Loadwise does not read presets or YAML configs, and the finding stays visible when one of them could decide the rule.

## How to review or fix

Loadwise can replace `var` with `let` when a TypeScript function starts with one local variable initialized to a string, number, boolean or `null` literal. The edit preserves later assignments. It skips possible conflicts such as a parameter with the same name, another declaration of the name or a call to `eval`. Calls and property reads in the initializer stay manual because they can trigger a read of the variable before initialization.

For other declarations, use `const` or, when the variable is reassigned, `let`. Check that no code reads the name before its declaration or outside the block it now belongs to.

A `.mjs` file containing just a `var` arrow function and a matching named export can be generated output. When the scan resolves a sibling `.ts` source, use `--all-findings` to review this pattern and check which file to edit.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "var-declaration": "off" }
}
```
