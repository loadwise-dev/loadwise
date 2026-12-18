---
id: postmessage-missing-origin-check
title: postmessage-missing-origin-check
description: "postMessage targets '*', or a window message listener reads event.data without checking origin or source."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

postMessage targets '*', or a window message listener reads event.data without checking origin or source.

Window listeners are read in three forms: `window.addEventListener('message', ...)`, a `window.onmessage = ...` handler, and an Angular `@HostListener('window:message', ['$event'])` method, where the `$event` argument is mapped to its parameter. A `@HostListener` that passes only `$event.data` is reported when the method reads it, because the method cannot check the sender. A separately mapped `$event.origin` or `$event.source` counts as a sender check. Workers, message ports and `self` in worker files are not windows and are not checked. Not covered: Angular `host: { '(window:message)': ... }` metadata and RxJS `fromEvent(window, 'message')`.

Literal bracket names such as `window['postMessage'](...)`, `window['addEventListener'](...)` and `event['origin']` are read like dot names. A listener that reads the event through a computed key is not reported.

Use `--all-findings` to see sender-validation advice for listeners whose only proven effects are browser console output or a bounded iframe dimension update. A listener that grows application state, uses an unbounded dimension, or has another unverified effect remains in the default report. Check the sender independently of what the listener does with the message.

A development-only route loader does not change a listener's visibility. An import can render the route component independently of the loader, and scoped or batched scans can omit that import.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "postmessage-missing-origin-check": "off" }
}
```
