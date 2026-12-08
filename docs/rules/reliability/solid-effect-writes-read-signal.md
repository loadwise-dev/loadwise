---
id: solid-effect-writes-read-signal
title: solid-effect-writes-read-signal
description: "A Solid effect sets a signal it also reads to a new value on every run, so it schedules itself forever."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A one-argument `createEffect`, `createRenderEffect` or `createComputed` from `solid-js` that reads a signal and, as an unconditional top-level statement (or variable initializer), sets that same signal to a value that is new on every run: arithmetic, string interpolation, or a new array, object, `RegExp` or instance (directly or returned by an updater arrow), as in `createEffect(() => setCount(count() + 1))`. The write marks the effect stale, so it runs again, writes again, and loops until Solid stops it with "Potential Infinite Loop".

Not reported: a write inside an `if`, a loop or a callback; a write that a `return` or `throw` before it can skip; values that may settle, such as a literal (`setReady(true)`), the getter itself (`setCount(count())`) or a call (`setCount(Math.min(count() + 1, 5))`); a signal created with options, which may set a custom `equals`; and async callbacks.

## How to review or fix

Derive the value with `createMemo` instead of copying it into another signal, read it with `untrack`, or guard the write so it settles.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "solid-effect-writes-read-signal": "off" }
}
```
