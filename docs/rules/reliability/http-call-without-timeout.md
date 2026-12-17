---
id: http-call-without-timeout
title: http-call-without-timeout
description: "An outgoing HTTP call has no timeout or abort signal."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

An outgoing HTTP call lacks a way to stop waiting if the upstream hangs. Some clients abort the request when a timeout expires. In Node's `http` and `https` clients, the `timeout` option only emits an event. Supply an abort signal or have the timeout handler destroy the request.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Libraries

- Global `fetch`, and `fetch` imported from `undici` or `node-fetch`: no `signal` (node-fetch v2 also accepts `timeout`).
- axios: the default instance with no `timeout` or `signal`, unless a default timeout is set first.
- got: `got(url)`, `got(options)` and `got.get|post|put|patch|delete|head(url)` with no `timeout` or `signal`. Instances from `got.extend()` are not checked.
- undici `request(url)` with no `signal`, `headersTimeout`, `bodyTimeout` or `dispatcher`. A project that calls `setGlobalDispatcher` anywhere is not checked for undici calls.
- superagent: an awaited `request.get|post|…(url)` chain, or one ended with `.then`, `.catch` or `.end`, with no `.timeout()`. A chain stored for later is not checked.
- Node `http`/`https` `request` and `get` with no `signal` or `agent` option and no `req.setTimeout()` callback or `'timeout'` listener that destroys or aborts the request; a `timeout` option alone does not count, because it only notifies. A request passed elsewhere is not checked.
- AWS SDK v3 clients created with no `requestHandler` option. A client given any `requestHandler` is not checked, even one without timeouts.

Pass a controller's signal in the request options, for example `fetch(url, { signal: controller.signal })`. The rule checks the request's own options even when the enclosing function creates a controller or schedules a timer.

Not covered: ky has a 10 s default `timeout`, so it is n/a. `cross-fetch`, `isomorphic-fetch` and `needle` are not recognized.

## How to review or fix

Set a timeout or an abort signal. The fix adds the library's own form: `signal: AbortSignal.timeout(10_000)` for fetch, undici and node-fetch, `timeout: 10_000` for axios, `timeout: { request: 10_000 }` for got and `.timeout(10_000)` for superagent. For `http.request` it adds `req.setTimeout(10_000, () => req.destroy(…))` after the declaration, because the `timeout` option only emits an event and does not abort the request. That fix is offered only when the request already has an `'error'` listener, because `destroy(error)` emits `'error'`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "http-call-without-timeout": "off" }
}
```
