---
id: interval-not-cleared
title: interval-not-cleared
description: "A setInterval handle is discarded or never cleared, so the timer outlives its owner."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A `setInterval` in a function outside any frontend lifecycle keeps no handle, or its handle never reaches `clearInterval`, so the timer outlives its owner. Loadwise follows aliases imported from `node:timers` and recognizes scoped cleanup with `using` or `await using`. Startup code and `unref()` timers are skipped. React, Preact and Vue files are skipped too, because their cleanup rules read every timer there.

Angular, Svelte, Solid and Lit files are read. A timer inside a lifecycle hook that a frontend cleanup rule covers is left to that rule: Angular's constructor of a `@Component` or `@Directive` and its init hooks (`angular-missing-cleanup`), `onMount` from `svelte` and the `$effect` rune (`svelte-missing-cleanup`), and `onMount`, `createEffect` and `createRenderEffect` from `solid-js` (`solid-missing-cleanup`). Lit timers in `connectedCallback` stay with this rule. A timer in an Angular `@Injectable({ providedIn: 'root' })` or `'platform'` service lives as long as the app and is skipped. Angular decorators are resolved through their `@angular/core` import, so an alias such as `Injectable as Service` or a namespace import such as `ng.Injectable` counts.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Decide who owns the timer and clear it when that owner stops.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "interval-not-cleared": "off" }
}
```
