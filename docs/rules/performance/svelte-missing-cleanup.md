---
id: svelte-missing-cleanup
title: svelte-missing-cleanup
description: "A Svelte onMount or $effect starts a timer, socket, observer or store subscription that no returned cleanup or onDestroy releases."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

An `onMount` callback imported from `svelte`, or a `$effect` or `$effect.pre` rune in a `.svelte.ts` or `.svelte.js` module, starts a resource that nothing releases. The resources are `setInterval` timers, `WebSocket` and `EventSource` connections, observers, RxJS subscriptions and Svelte store subscriptions (`store.subscribe(...)`) whose unsubscriber is dropped.

A handle kept in a variable or field counts as released as soon as anything reads it other than one of its own non-releasing methods (such as `socket.send()` or `observer.observe(el)`), so a cleanup in another hook, a helper or a returned function keeps the rule quiet. A handle that is passed elsewhere, stored in a collection or chained (`new ResizeObserver(cb).observe(el)`) is not followed and is not reported. Return a cleanup function from `onMount` or `$effect`, or release the resource in `onDestroy`. Observers and subscriptions to a source that may complete appear with `--all-findings`. Event listeners in these hooks are reported by `node-event-listener-leak`, and timers outside them by `interval-not-cleared`. The runes are matched only in rune modules, where they are compiler globals, and a local function named `$effect` is not the rune.

A project scan reads imported `onMount` hooks in `.ts` and `.js` modules and in supported inline script blocks of `.svelte` components included by the project config. The `$effect` check requires a `.svelte.ts` or `.svelte.js` rune module.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "svelte-missing-cleanup": "off" }
}
```
