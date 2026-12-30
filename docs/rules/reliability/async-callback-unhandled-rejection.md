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

An async callback given to `.on`/`.once`, a timer, `queueMicrotask`, `process.nextTick` or `cron.schedule` can reject without a handler. The caller may ignore the returned promise. An unhandled rejection can terminate the process, depending on Node's settings and the application's error handlers.

Loadwise checks the argument that actually runs. In `setTimeout(enqueue, 1000, async () => load())`, the timer calls `enqueue` and passes the function to it as data. In `setTimeout(async () => load(), 1000)`, the timer ignores the returned promise. A callback can also reject by rethrowing in a catch block.

Probot waits for webhook handlers registered with `app.on(...)`. Loadwise checks the receiver's declared parameter type or constructor against the `Probot` export from `probot`. Other emitters using the same event names still need rejection handling.

The check accounts for same-file async helpers that handle failure and return a primitive fallback. An untyped return covered only by a declared primitive result is reported as contextual. The rule also follows const callbacks and private function-valued fields on `this`. When a helper catches a promise rejection or handles a failed await by reporting it and returning a fallback, possible failures in argument evaluation or recovery are marked contextual. Those findings do not offer a wrapping edit. A rethrow, a returned promise that can reject, or a separate unguarded await still needs attention.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The preview uses a supported module logger only when the binding is visible. It awaits the logging call and falls back to `globalThis.console.error` if lookup or logging fails. A class field like `this.logger` does not introduce a bare `logger` variable. Handle errors manually when a local binding, `with` or direct `eval` can interfere with the fallback.

The generated fix wraps the whole callback body in a try/catch that logs errors and requires review. Handle the finding manually when statements follow the last top-level statement containing an await or when a return value might be an unawaited promise. For example, `return retry()` can bypass the new catch, while `return await retry()` lets the catch handle a rejection. Keep success-only work in the try block and put cleanup that must run on failure in a finally block. Handle cleanup errors too, since the caller ignores the callback's promise.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "async-callback-unhandled-rejection": "off" }
}
```
