---
id: async-callback-unhandled-rejection
title: async-callback-unhandled-rejection
description: "An async callback given to an event emitter, timer or scheduler may leave a rejection unhandled."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

An async callback given to `.on`/`.once`, a timer, `process.nextTick` or `cron.schedule` can reject without a handler. The caller may ignore the returned promise. An unhandled rejection can terminate the process, depending on Node's settings and the application's error handlers.

The check accounts for same-file async helpers that handle failure and return a primitive fallback. An untyped return covered only by a declared primitive result is reported as contextual. The rule also follows const callbacks and private function-valued fields on `this`. When a helper catches a promise rejection or handles a failed await by reporting it and returning a fallback, use `--all-findings` to review possible failures in argument evaluation or recovery. Those contextual findings do not offer a wrapping edit. A rethrow, a returned promise that can reject, or a separate unguarded await still needs attention.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The preview uses a supported module logger only when the binding is visible. It awaits the logging call and falls back to `globalThis.console.error` if lookup or logging fails. A class field like `this.logger` does not introduce a bare `logger` variable. Handle errors manually when a local binding, `with` or direct `eval` can interfere with the fallback.

The generated fix wraps the whole callback body in a try/catch that logs errors and requires review. When statements follow the last top-level statement containing an await, handle the finding manually. Keep success-only work in the try block and put cleanup that must run on failure in a finally block. Handle cleanup errors too, since the caller ignores the callback's promise.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "async-callback-unhandled-rejection": "off" }
}
```
