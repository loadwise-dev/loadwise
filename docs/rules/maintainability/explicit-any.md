---
id: explicit-any
title: explicit-any
description: "An explicit any type turns off type checking for a value."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
---

## What it flags

An explicit `any` in TypeScript source: annotations such as `: any`, `any[]`, `Record<string, any>` or `Promise<any>`, type arguments, `as any`, `<any>value` and `catch (error: any)`. Each function signature, member, variable, type alias, cast or call is reported once, however many `any` tokens it holds.

The finding is at the default level when the `any` is part of the module's surface: an exported function's parameters or return type, an exported type alias or interface, or a public member of an exported class, where the missing types spread to every caller. Other uses are contextual:

- local variables, casts, call type arguments and `catch` variables;
- `any` as a type argument of a generic other than the built-in containers (`Array`, `Record`, `Promise`, `Map`, `Set`, `Partial`, `Readonly`), or as a type parameter default, where it usually means "any instantiation" and `unknown` fails variance checks;
- a line whose ESLint, oxlint or Biome `no-explicit-any` rule is switched off by a directive.

Loadwise also treats `api/types.ts` as contextual in a Joplin plugin with an update script that runs `yo joplin --update`, the plugin manifest and the framework declarations. Updating the framework replaces those API types. Hand-written types under `src` still receive the usual checks.

A finding in test support code is contextual too: a module that imports `vitest`, `@jest/globals` or `@testing-library/*`, or a top-level statement that creates test doubles, such as with `jest.fn()` or `vi.mock()`. A type-only import does not count, and neither does a module that checks for a test runner, such as with `typeof jest`. A module that imports the framework is also not treated this way when its package is not private and lists the framework in `peerDependencies`, because such a package helps other projects test.

It stays quiet for `extends` constraints and conditional-type patterns such as `T extends (...args: any[]) => any`, which `unknown` cannot express; for a `...args: any[]` rest parameter in a mixin constructor type or construct signature, such as `type Constructor<T> = new (...args: any[]) => T`, which TypeScript requires for mixin classes (TS2545), when the signature sits in a type parameter's constraint or returns a type parameter of the enclosing type alias or interface; for the implementation signature of an overloaded function, which callers never see; and for `value as any as T`, which [double-type-assertion](double-type-assertion.md) reports. Declaration files, test, fixture and Storybook files, generated code (including GraphQL Code Generator output) and vendored code are skipped.

## How to review

Name the real type where it is known. Otherwise use `unknown` and narrow the value before use, for example with `typeof`, `instanceof Error` or a schema. Replacing `any` with `unknown` usually needs those narrowing changes at each use, so there is no automatic fix. Mark a deliberate case with `// loadwise-reviewed explicit-any -- <reason>` on the line above.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "explicit-any": "off" }
}
```
