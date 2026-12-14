---
id: tsconfig-strict-disabled
title: tsconfig-strict-disabled
description: "A tsconfig turns off strict type checking."
checker: maintainability
group: "What gets checked"
impact: medium
fixable: manual
---

## What it flags

A `tsconfig*.json` with `"strict": false`, or whose `compilerOptions` set `strictNullChecks` or `noImplicitAny` to `false`. If a relative base sets one of these options and falls outside the scan, the report points to the inheriting config's `extends` entry.

It also flags:

- A config where strict mode is on, set in the config, inherited through a relative `extends` or by default on TypeScript 6.0 and later, that turns `strictFunctionTypes`, `strictBindCallApply`, `noImplicitThis`, `useUnknownInCatchVariables` or `strictBuiltinIteratorReturn` back to `false`, in the config itself or in a relative base. An opt-out in a scanned `tsconfig*.json` base that has strict mode on is reported on that base only. `strictPropertyInitialization` is not reported because decorator-based frameworks turn it off by design. `alwaysStrict` is not reported because it only controls emitted `"use strict"` prologues.
- A config that never sets `strict`, directly or through a relative `extends` chain, in a project whose nearest installed `typescript`, or without one its nearest declared `typescript` (each looked up from the config's folder to the repository root, even past the scanned folder), is a version before 6.0, where `strict` defaults to off. It is not reported when the TypeScript version is unknown or a range such as `>=5`, when any `extends` entry is a package such as `@tsconfig/strictest` (the scan does not read packages), when the config compiles nothing itself (`"files": []` or `"include": []` and no other selector), when a config not named `tsconfig.json` is extended by another checked config and selects no files of its own with `include` or `files`, when it only inherits the gap from a parent config that is reported, or when it turns on `strictNullChecks` and `noImplicitAny` one by one.

Relative `extends` entries are followed up to the repository root, also when a workspace package is scanned alone. The message names only the checks that the config leaves off.

Configs for tests (`tsconfig.test.json`, `tsconfig.spec.json`, files under test folders), templates, fixtures and examples are skipped. This includes configs under `sample/` or `samples/` folders and folders whose name starts with `example-`, `example_`, `sample-` or `sample_`, such as `example-apps/`. A `jsconfig.json` is not checked, because its strict flags only apply to JavaScript files when `checkJs` is on.

## How to review or fix

Each finding names the setting and what it lets through:

- `strictNullChecks` off: `null` and `undefined` fit every type, so a missing value reaches code that reads a property of it.
- `noImplicitAny` off: an untyped parameter or variable becomes `any`, and nothing that flows through it is checked.
- `strictFunctionTypes` off: a callback that accepts a narrower parameter type than the caller passes still compiles.
- `strictBindCallApply` off: `bind`, `call` and `apply` accept arguments of any type and count.
- `noImplicitThis` off: a `this` of type `any` in a detached function or callback is not checked.
- `useUnknownInCatchVariables` off: a catch variable is `any`, so code reads `error.message` on values that may not be errors.
- `strictBuiltinIteratorReturn` off: the return value of a built-in iterator is `any` instead of `undefined`.

Turn on `"strict": true` and fix the errors it reports. In a large project, turn the flags on one at a time, starting with `strictNullChecks` and `noImplicitAny`, and remove each override once its errors are fixed.

The review-only preview compares TypeScript errors before and after changing an explicit `"strict": false` in the project's root `tsconfig.json`. It checks one compiler project and skips configs that use project references or are directly extended by a discovered `tsconfig*.json` or `jsconfig.json`. Check any other dependent projects separately before applying the edit. The preview typechecks the project twice, so it is built only when a fix is requested with `loadwise maint --fix`, `--fix --only <id>` or `loadwise fix`. An ordinary scan, including the JSON report and `loadwise check`, lists the finding without it.

Preview compilation reads files inside the project and permits the bundled TypeScript libraries. It omits the preview if those checks require external compiler inputs or exceed a combined budget of 1,024 input reads or 16 MiB. The maintainability finding is still reported.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "tsconfig-strict-disabled": "off" }
}
```
