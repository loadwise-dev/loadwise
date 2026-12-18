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

A Solid 1.x `createEffect`, `createRenderEffect` or `createComputed` from `solid-js` (a callback, optionally followed by a literal initial value; the callback may be inline, an unreassigned function declaration, or a `const` function passed by name) that reads a signal and, as an unconditional top-level statement, variable initializer or `return`, sets that same signal to a value that is new on every run: arithmetic, string interpolation, or a new array, object, `RegExp` or instance (directly or returned by an updater function, whose every `return` must give such a value), or the negation of its own value (`setReady(!ready())`, `setReady((ready) => !ready)`), as in `createEffect(() => setCount(count() + 1))`. A read counts when the effect makes it directly, inside the setter's updater (which runs straight away), or through a `createMemo` that returns a fresh literal reference or directly offsets or scales a getter by a constant, as in `createMemo(() => count() * 2)`. The write marks the effect stale, so it runs again, writes again, and loops until Solid stops it with "Potential Infinite Loop".

An updater that writes to its previous-value parameter can settle even if its final expression is arithmetic or a negation. A memo with a constant result such as `count() * 0` does not supply a changing dependency.

A memo that constructs a built-in `Date` from a signal read supplies a new reference each time that input changes.

Not reported: a write inside an `if`, a loop or a callback; a write that a `return` or `throw` before it can skip (a `throw` its own `try` block catches does not count); values that may settle, such as a literal (`setReady(true)`), the getter itself (`setCount(count())`), a call (`setCount(Math.min(count() + 1, 5))`) or an updater with a `return` that gives one of those; a memo that may settle, such as `createMemo(() => count() > 5)`; a signal created with options that set `equals`, spread or pass a variable (options that only set `name` keep the default check and are reported); a Solid 2 effect, whose second argument is an effect function or `{ effect, error }` bundle, or any second argument that is not a literal; a callback held in a `let` variable; and async callbacks.

Only callbacks passed to recognised Solid setters contribute reads from a function argument. This excludes reads in deferred callbacks, within `untrack` or after a setter updater has suspended. For `createMemo(compute, initialValue, options)`, the third argument controls equality. Literal Solid 1.x effect initial values can include object properties with quoted and numeric keys.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Derive the value with `createMemo` instead of copying it into another signal, read it with `untrack`, or guard the write so it settles.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "solid-effect-writes-read-signal": "off" }
}
```
