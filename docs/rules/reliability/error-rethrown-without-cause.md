---
id: error-rethrown-without-cause
title: error-rethrown-without-cause
description: "A catch block throws a new error without the caught one, so the original message and stack are lost."
checker: reliability
group: "Source rules"
impact: low
fixable: inline
---

## What it flags

A `catch (err)` block does nothing except throw a new built-in error without using `err`, so the replacement loses the original message and stack.

For a `confirmed` finding, Loadwise must resolve the caught variable and identify a one-argument call to the built-in `Error`, with or without `new`. The corresponding `try` must use the result of an awaited call, call `JSON.parse` or `readFile`, or be nested inside another `catch`. For example, `return await read()` uses the result. A standalone `await write()` does not qualify on its own.

If the `try` block checks an awaited result and throws an `Error` with the same literal message, Loadwise keeps the finding for review. A caller may intentionally receive the same message for an invalid result and a failed request.

This rule is hidden by default except when Loadwise confirms the following behavior. This catch throws a new Error without passing on the caught exception. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Pass `{ cause: err }`. Only a block whose single statement throws a built-in `Error` class counts. A block that uses the caught value anywhere or does anything else first (such as reporting to the user), a `catch` without a binding or with an `_` name, and domain or HTTP errors (`AppError`, Nest `*Exception`) are skipped. Fixture, e2e, test-helper and migration folders are skipped too.

Loadwise offers a reviewed edit for a direct call to the built-in `Error` with a message and a simple catch binding when the project targets ES2022 or later and includes the standard ErrorOptions library. The preview preserves the message and ordinary literal options. Review the intended error context and confirm that deployed runtimes support ErrorOptions.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "error-rethrown-without-cause": "off" }
}
```
