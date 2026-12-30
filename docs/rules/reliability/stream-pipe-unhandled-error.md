---
id: stream-pipe-unhandled-error
title: stream-pipe-unhandled-error
description: "A stream is piped with .pipe() and no error handling, so a stream error can crash the process or leak the file."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

The rule flags a Node `.pipe()` chain when any source, transform or destination lacks an `error` listener or a completion helper such as `pipeline` or `finished` covering that stream. A listener on the destination alone cannot handle errors from upstream. The rule skips pipes that compose imported Effect or RxJS operators and files classified as test sources or fixtures. A stream known only by its name is contextual.

This rule is hidden by default, except for the findings it marks `confidence: "confirmed"`, which show: in those, a request handler pipes a file or network stream and nothing handles its error, so one failed stream crashes the program. Its other findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show all of them by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Fix (review): `await pipeline(...)` from `node:stream/promises`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "stream-pipe-unhandled-error": "off" }
}
```
