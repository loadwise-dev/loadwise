---
id: lit-state-mutated-in-place
title: lit-state-mutated-in-place
description: "A Lit reactive property is mutated in place with no reassignment or requestUpdate(), so the element does not re-render."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A Lit reactive property declared with `@state()` or `@property()` (from `lit`, `lit/decorators.js`, `lit-element` or `@lit/reactive-element`) is changed in place: `this.items.push(item)` (also `pop`, `shift`, `unshift`, `splice`, `sort`, `reverse`, `fill`, `copyWithin`, and Map/Set `set`, `add`, `delete`, `clear`), `this.items[0] = item` `this.filter.query = query`, `this.user.profile.name = name` or `this.stats.clicks++`; decorated auto-accessors (`@state() accessor items`) count too. A nested change counts only while each step below the value is plain data (an array, Map, Set or a type the project declares), so `this.anchor.style.left = left` on a DOM element is not reported. Lit compares the old and new value by reference, so the element does not re-render.

Not reported:

- Nested access through a computed getter that can return a copy of the stored value.
- A method that later assigns the property a new value or calls `this.requestUpdate()`, unless a `return` or `throw` statement between them means it never runs. Reassigning the same reference (`this.items = this.items`) passes Lit's identity check and is still reported.
- A change in the constructor, `willUpdate` or before `super.update()` on the same execution path in the `update` method. A render call followed by an uncaught throw before the mutation is on a different path. Calls inside nested callbacks are outside this check because their execution order depends on when the callback runs.
- A property whose decorator sets a custom `hasChanged`.
- A method call when the value is not an array, Map or Set: the type decides, and without a type the initial value must be an array literal or `new Map()`/`new Set()` (for a value nested below the property, only the type decides).
- Properties declared through `static properties` instead of decorators.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Assign a new value (`this.items = [...this.items, item]`) or call `this.requestUpdate()` after the change.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "lit-state-mutated-in-place": "off" }
}
```
