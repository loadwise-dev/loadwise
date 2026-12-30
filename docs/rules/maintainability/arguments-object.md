---
id: arguments-object
title: arguments-object
description: "A function reads the arguments object instead of declaring a rest parameter."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
---

## What it flags

A read of the `arguments` object in a function, method or constructor without named parameters, including through a nested arrow function. The rule checks ES modules, `.mjs`, `.cjs`, `.mts`, `.cts` and TypeScript files. The object is array-like and lacks the useful element types of a rest parameter. Each function is reported once, at its first use. Getters and setters have fixed parameter lists and are skipped.

If the function already declares an unused rest parameter and only reads `arguments.length` or indexed values such as `arguments[i]`, the finding suggests reusing the existing array. With a rest parameter present, the finding stays contextual when the function uses both separately, passes the original object to another function or writes to it.

It stays quiet for property names such as `call.arguments`, `{ arguments: 1 }` and `const { arguments: args } = call`; for functions that also declare named parameters, where `arguments.length` tells an omitted argument from `undefined` and `super(...arguments)` forwards everything, so a rest parameter would replace the typed signature; for `callback.apply(this, arguments)`, which hands the call on as it came; for `dataLayer.push(arguments)`, the analytics snippet idiom whose gtag reader needs a real arguments object; for lines under `// eslint-disable-next-line prefer-rest-params` and minified lines; for top-level code; for plain `.js` scripts that are not modules, which may target older runtimes; for files that declare their own `arguments` binding; and for declaration files, generated and vendored code.

Some findings are only shown with `--all-findings`:

- the project's ESLint config clearly turns `prefer-rest-params` off for the file;
- the function only passes `arguments` on whole to another call, as in `send(...arguments)` or `target.apply(null, arguments)`, and never reads it. `Math.max(...arguments)` uses the values, so it is still shown.

## How to review

Declare a rest parameter and use the array:

```ts
function sum(...values: number[]) {
  return values.reduce((a, b) => a + b, 0);
}
```

Forwarding with `fn.apply(this, arguments)` becomes `fn.apply(this, args)` or `fn.call(this, ...args)`. There is no automatic fix.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "arguments-object": "off" }
}
```
