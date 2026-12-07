---
id: angular-missing-cleanup
title: angular-missing-cleanup
description: "An Angular component or directive starts a timer, socket, observer or global listener in its constructor or init hook that nothing releases."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

An Angular `@Component` or `@Directive` class starts a resource in its constructor, `ngOnInit`, `ngOnChanges`, `ngAfterViewInit` or `ngAfterContentInit`, and nothing in the class can release it, so it keeps running after the component is destroyed and every new instance adds another. The resources are `setInterval` timers, `WebSocket` and `EventSource` connections, `ResizeObserver`, `IntersectionObserver` and `MutationObserver` instances, `Renderer2.listen('window' | 'document' | 'body', ...)` whose unlisten function is dropped, and a `window` or `document` listener with a named handler that the class never removes for that event and target.

A handle kept in a variable or field counts as released as soon as anything reads it other than one of its own non-releasing methods (such as `socket.send()` or `observer.observe(el)`), so a cleanup in another hook, a helper or a returned function keeps the rule quiet. A handle that is passed elsewhere, stored in a collection or chained (`new ResizeObserver(cb).observe(el)`) is not followed and is not reported. A release in `ngOnDestroy`, in an `inject(DestroyRef).onDestroy()` callback or in any other method of the class counts. Observers appear with `--include-contextual`, because one attached to the component's own element is collected with it.

RxJS `.subscribe()` belongs to `angular-subscribe-without-cleanup`, and a listener with an inline handler belongs to `dom-listener-without-cleanup`. `@Injectable` services are not components and are not read here; `interval-not-cleared` reads their timers and skips services provided in `root` or `platform`, whose timers live as long as the app.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-missing-cleanup": "off" }
}
```
