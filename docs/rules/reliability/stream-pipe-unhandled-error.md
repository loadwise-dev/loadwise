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

The rule flags a Node `.pipe()` chain when any source, transform or destination lacks an `error` listener or a completion helper such as `pipeline` or `finished` covering that stream. A listener on the destination alone cannot handle errors from upstream. The rule skips RxJS pipes and files classified as test sources or fixtures. A stream known only by its name is contextual.

## How to review or fix

Fix (review): `await pipeline(...)` from `node:stream/promises`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "stream-pipe-unhandled-error": "off" }
}
```
