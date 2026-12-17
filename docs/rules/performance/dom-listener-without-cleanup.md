---
id: dom-listener-without-cleanup
title: dom-listener-without-cleanup
description: "A window or document listener uses an inline function with no AbortSignal or once, so it can never be removed."
checker: performance
group: "Source checks"
impact: low
fixable: inline
---

## What it flags

A window or document listener uses an inline function with no AbortSignal or once, so it can never be removed.

A listener inside a React effect, a Vue `onMounted`, a Svelte `onMount` or `$effect`, or a Solid `onMount`, `createEffect` or `createRenderEffect` is left to the component cleanup rules and `node-event-listener-leak`, which read the cleanup those hooks return or register.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dom-listener-without-cleanup": "off" }
}
```
