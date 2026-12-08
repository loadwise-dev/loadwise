---
id: solid-missing-cleanup
title: solid-missing-cleanup
description: "A Solid onMount or effect starts a timer, socket, observer or subscription with no onCleanup that releases it."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

An `onMount`, `createEffect` or `createRenderEffect` callback imported from `solid-js` starts a resource that nothing releases. The resources are `setInterval` timers, `WebSocket` and `EventSource` connections, observers and RxJS subscriptions. An effect reruns whenever what it reads changes, so each run adds another resource.

A handle kept in a variable or field counts as released as soon as anything reads it other than one of its own non-releasing methods (such as `socket.send()` or `observer.observe(el)`), so a cleanup in another hook, a helper or a returned function keeps the rule quiet. A handle that is passed elsewhere, stored in a collection or chained (`new ResizeObserver(cb).observe(el)`) is not followed and is not reported. Release it in an `onCleanup` callback, inside the effect or in the component. Observers and subscriptions to a source that may complete appear with `--include-contextual`. Event listeners in these hooks are reported by `node-event-listener-leak`, and timers outside them by `interval-not-cleared`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "solid-missing-cleanup": "off" }
}
```
