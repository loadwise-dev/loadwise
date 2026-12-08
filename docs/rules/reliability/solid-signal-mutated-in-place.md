---
id: solid-signal-mutated-in-place
title: solid-signal-mutated-in-place
description: "The value of a Solid signal is mutated in place, so the signal sees the same reference and nothing updates."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

The value of a `createSignal` from `solid-js` is changed in place through its getter: `items().push(item)` (also `pop`, `shift`, `unshift`, `splice`, `sort`, `reverse`, `fill`, `copyWithin`, and Map/Set `set`, `add`, `delete`, `clear`), `items()[0] = item`, `user().name = name`, `user().count++` or `delete user().name`. The signal compares values by reference, so nothing that reads it updates, even if the setter is then called with `items()`.

Not reported:

- A signal created with options, which may set `equals: false`.
- A later call in the same function that hands the setter anything other than the getter's own value, such as `setItems([...items()])` or an updater function.
- A change made directly in the function that creates the signal, which runs before the first render reads it.
- A method call when the value is not an array, Map or Set: the type decides, and without a type the initial value must be an array literal or `new Map()`/`new Set()`.
- Stores (`createStore`, `produce`), whose proxies are meant to be changed through their setter.

## How to review or fix

Set a new value, as in `setItems([...items(), item])`, or keep mutable collections in a store.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "solid-signal-mutated-in-place": "off" }
}
```
