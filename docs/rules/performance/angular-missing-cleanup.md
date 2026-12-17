---
id: angular-missing-cleanup
title: angular-missing-cleanup
description: "An Angular component or directive starts a timer, socket, observer or global listener in a constructor or init hook nothing releases."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

An Angular `@Component` or `@Directive` class starts a resource in its constructor, `ngOnInit`, `ngOnChanges`, `ngAfterViewInit` or `ngAfterContentInit`, and nothing in the class can release it, so it keeps running after the component is destroyed and every new instance adds another. The resources are `setInterval` timers, `WebSocket` and `EventSource` connections, `ResizeObserver`, `IntersectionObserver` and `MutationObserver` instances, `Renderer2.listen('window' | 'document' | 'body', ...)` whose unlisten function is dropped, and a `window` or `document` listener with a named handler that the class never removes for that event and target.

A handle kept in a variable or field counts as released as soon as anything reads it other than one of its own non-releasing methods (such as `socket.send()` or `observer.observe(el)`), so a cleanup in another hook, a helper or a returned function keeps the rule quiet. A handle that is passed elsewhere, stored in a collection or chained (`new ResizeObserver(cb).observe(el)`) is not followed and is not reported. A release in `ngOnDestroy`, in an `inject(DestroyRef).onDestroy()` callback or in any other method of the class counts, whether it reads `this.timer` or `this['timer']`. A base class's `ngOnDestroy` counts too while Angular still runs it, that is unless the class overrides `ngOnDestroy` without calling `super.ngOnDestroy()`. When a base class is not in the project's source, a handle kept on `this` and a global listener are not reported. A removal through a `const` alias of the target, such as `const target = window; target.removeEventListener(...)`, matches the listener. Observers appear with `--all-findings`, because one attached to the component's own element is collected with it.

RxJS `.subscribe()` belongs to `angular-subscribe-without-cleanup`, and a listener with an inline handler belongs to `dom-listener-without-cleanup`. `@Injectable` services are not components and are not read here; `interval-not-cleared` reads their timers and skips services provided in `root` or `platform`, whose timers live as long as the app.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-missing-cleanup": "off" }
}
```
