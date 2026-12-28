---
id: unused-import
title: unused-import
description: "An imported name is never used in the file."
checker: maintainability
group: "What gets checked"
impact: low
fixable: inline
---

## What it flags

An imported name is never used in the file. Type positions, `typeof`, re-exports, decorators, JSDoc references and the `React` import under the classic JSX runtime count as use, and side-effect imports are never reported. A property or member name with the same spelling, or a parameter, local, catch or loop variable that shadows the import, does not count as use. A `var` anywhere in a function body, even in a nested block, hides the import from that whole body, but not from parameter defaults. Decorators and computed member names count even when the method has a parameter of the same name, because they run outside its parameter scope. Skipped when `noUnusedLocals` is on, since the compiler reports it, when an eslint-disable comment names `no-unused-vars` or `@typescript-eslint/no-unused-vars`, and in codemod `*.input` / `*.output` fixtures, fixture folders, docs, examples, vendored code and assets. The fix removes the unused name, together with other names of the same import that the scan also reported. Removing a whole value import or the last value name in a mixed import requires review because the module may have side effects.

With classic JSX, a Babel `pragma` can select a different factory, such as `h`. An import named by `pragmaFrag` counts as used when the file contains JSX fragments. For Taro 1 and 2, Loadwise treats `Taro` as the default JSX factory.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unused-import": "off" }
}
```
