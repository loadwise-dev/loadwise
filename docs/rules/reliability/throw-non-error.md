---
id: throw-non-error
title: throw-non-error
description: "A string, number or object literal is thrown instead of an Error, so there is no stack trace."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

`throw` of a string, template, number, object literal, array, boolean, `null` or global `undefined` gives no stack trace and fails `instanceof Error` checks in callers. Throw an `Error` or a subclass. Thrown variables and call results are not judged. An object literal that spreads an error and copies its `stack`, such as `{ ...error, stack: error.stack }` with no later property that may replace `stack`, keeps the trace and is not reported, although it still fails `instanceof Error` checks.

When a checked result's `error` property is destructured into a constant typed as `any` and the thrown clone explicitly copies its stack, Loadwise keeps a contextual finding. Check the original error type and whether callers need an `Error` instance. A different source, a missing stack on a known type, or an overwrite keeps the normal warning.

A parser can use a private sentinel when the nearest catch consumes the thrown value and returns a fallback. A catch that passes the value on or rethrows it keeps the diagnostic.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Select a plain string literal finding individually to preview wrapping it in a built-in `Error`. The preview requires the compiler to resolve the built-in constructor and the project sources to have no detected writes to that binding. Before applying the edit, Loadwise checks the project file inventory and the source text used to build the preview. The editor checks open buffers as well as saved files and limits how many files and bytes it reads for one edit. Catch handlers then receive an object. Review any equality or type checks that depend on the original string.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "throw-non-error": "off" }
}
```
