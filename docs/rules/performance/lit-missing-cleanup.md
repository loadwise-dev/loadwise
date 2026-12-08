---
id: lit-missing-cleanup
title: lit-missing-cleanup
description: "A Lit element starts a socket, observer, subscription or global listener in connectedCallback or firstUpdated that nothing releases."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A class that extends `LitElement` (from `lit` or `lit-element`) or `ReactiveElement` (from `@lit/reactive-element`) starts a resource in `connectedCallback` or `firstUpdated`, and nothing in the class can release it. Lit calls `connectedCallback` again every time the element is re-attached, so the resource leaks once per attach. The resources are `WebSocket` and `EventSource` connections, observers, RxJS subscriptions, and a `window` or `document` listener with a named handler that the class never removes for that event and target.

A handle kept in a variable or field counts as released as soon as anything reads it other than one of its own non-releasing methods (such as `socket.send()` or `observer.observe(el)`), so a cleanup in another hook, a helper or a returned function keeps the rule quiet. A handle that is passed elsewhere, stored in a collection or chained (`new ResizeObserver(cb).observe(el)`) is not followed and is not reported. Release the resource in `disconnectedCallback`. Observers and subscriptions to a source that may complete appear with `--include-contextual`.

A class built with a mixin (`extends Mixin(LitElement)`) or from another base class is not proven to be a Lit element and is skipped. Timers are left to `interval-not-cleared`, which already reads Lit files, and listeners with an inline handler to `dom-listener-without-cleanup`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "lit-missing-cleanup": "off" }
}
```
