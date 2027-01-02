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

This rule is shown by default for two confirmed patterns. This request handler pipes a file or network stream, which reports a failed read, write or download through an `error` event, and no code here listens for it, so one failure becomes an uncaught exception, which ends a Node process by default. This request handler pipes a stream from a database cursor. If a cursor read fails, `Readable.from` emits an `error` event on the source. No listener handles it, so Node exits by default. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The development build also recognizes a request handler that pipes a stream returned by a helper. In this case, the helper returns `Readable.from` over an async generator that reads a Kysely query cursor with `for await...of`. A failed cursor read can emit an error on the readable even when the HTTP response has its own error listener.

Trace errors from the source through every transform to the destination. If the handler owns the whole chain, consider `await pipeline(source, destination)` from `node:stream/promises` and handle its rejection. For an HTTP response, check whether destroying the stream on failure would close the connection before you can send an error response. If you keep `.pipe()`, handle errors and cleanup on each stream.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "stream-pipe-unhandled-error": "off" }
}
```
