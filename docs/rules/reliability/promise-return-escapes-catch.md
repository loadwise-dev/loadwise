---
id: promise-return-escapes-catch
title: promise-return-escapes-catch
description: "Returning a promise directly from a protected try block can bypass its catch on rejection."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

An async function returns a typed promise directly from the `try` block of a `try`/`catch`. A rejection can bypass that catch.

A catch that only rethrows the same error, such as `catch (error) { throw error; }`, leaves rejection handling to the caller either way. Loadwise still checks for an outer catch that handles the error and for cleanup that could release a resource before the operation finishes.

When the returned helper catches its own awaited failures, Loadwise marks the rejection warning as contextual. Resource cleanup can still run too early. For example, a `finally` block can release a connection while the helper is still using it.

For example, `return new Promise(resolve => resolve(load()))` can reject if `load()` returns a promise that rejects. This can happen even when the executor takes only a `resolve` parameter.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `return await` when the local catch owns the failure. If a `.then()` callback returns a promise and the following `.catch()` calls another operation, that operation can be a retry or a fallback even if its result is discarded. When the local catch can recover, Loadwise makes the finding contextual and withholds the edit so that the downstream handler can still run.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "promise-return-escapes-catch": "off" }
}
```
