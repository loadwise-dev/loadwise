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

A `catch (err)` block throws `new SomeError(...)` while the block never mentions `err`, so the original message and stack are lost.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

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
