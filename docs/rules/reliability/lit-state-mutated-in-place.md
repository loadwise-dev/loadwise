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

A Lit reactive property declared with `@state()` or `@property()` (from `lit`, `lit/decorators.js`, `lit-element` or `@lit/reactive-element`) is changed in place: `this.items.push(item)` (also `pop`, `shift`, `unshift`, `splice`, `sort`, `reverse`, `fill`, `copyWithin`, and Map/Set `set`, `add`, `delete`, `clear`), `this.items[0] = item` `this.filter.query = query` or `this.stats.clicks++`; decorated auto-accessors (`@state() accessor items`) count too. Lit compares the old and new value by reference, so the element does not re-render.

Not reported:

- A method that later reassigns the same property or calls `this.requestUpdate()`.
- A change in the constructor, `willUpdate` or `update`, which run before the render that reads it.
- A property whose decorator sets a custom `hasChanged`.
- A method call when the value is not an array, Map or Set: the type decides, and without a type the initial value must be an array literal or `new Map()`/`new Set()`.
- Properties declared through `static properties` instead of decorators.

## How to review or fix

Assign a new value (`this.items = [...this.items, item]`) or call `this.requestUpdate()` after the change.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "lit-state-mutated-in-place": "off" }
}
```
