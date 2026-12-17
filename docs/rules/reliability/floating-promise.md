---
id: floating-promise
title: floating-promise
description: "A caller may ignore an asynchronous failure or continue before the work finishes."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

A promise-returning call is a bare statement in an async function or request handler, or `array.forEach(async ...)` runs awaits nobody waits for. Returning, awaiting, using `void`, or attaching a rejection callback suppresses the bare-call warning. Omitted or nullish callbacks do not handle rejections.

When `@types/fs-extra` or `@types/node` is missing, promise-returning `fs-extra` and `fs/promises` methods still count even though their calls type as `any`. This covers imported and required modules including `fs-extra/esm`, `fs.promises`, inline `require(...)` receivers and `.then()` or `.finally()` chains without a rejection callback. An `fs-extra` call whose last argument after the path is a function, an untyped value or a spread may be in callback mode and is not reported.

A non-async arrow or function callback passed to `forEach` counts as part of the function that calls `forEach`, so `emails.forEach((email) => { sendWelcomeEmail(email); })` inside an async function or request handler is reported. `forEach` is matched by name, and only the standard array method or an untyped call is followed. A `forEach` declared in project or package code may store the callback for later and is not followed, and neither is a generator callback, which `forEach` never runs.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `--all-findings` to review calls to helpers that appear to catch their own failures. A literal option can skip an unguarded branch at one call site while another call still needs a handler. Check whether logging or cleanup can throw, whether recovery returns a promise that can reject, and whether the caller must wait for completion.

Inside an async callback given to `.on`, `.once`, `.addListener`, `.addEventListener`, `.prependListener` or `.prependOnceListener`, no `await` fix is offered: the emitter ignores the callback's promise, so awaiting would still leave the rejection unhandled. Attach `.catch(handler)` to the call instead.

Test files and helpers listed under `fireAndForget` in the policy are skipped.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "floating-promise": "off" }
}
```
