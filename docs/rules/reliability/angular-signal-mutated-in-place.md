---
id: angular-signal-mutated-in-place
title: angular-signal-mutated-in-place
description: "The value of an Angular signal is mutated in place, so the signal sees the same reference and notifies no reader."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

The value of a writable `signal()` from `@angular/core` is changed in place through its getter: `this.items().push(item)` (also `pop`, `shift`, `unshift`, `splice`, `sort`, `reverse`, `fill`, `copyWithin`, and Map/Set `set`, `add`, `delete`, `clear`), `this.items()[0] = item` `this.user().name = name` or `this.user().count++`. Signals compare values with `Object.is`, so templates, `computed` and effects that read the signal are not notified, even if `.set(this.items())` follows. Angular removed `mutate()` in v17, so there is no in-place update API.

Not reported:

- A signal created with options, which may set a custom `equal`.
- A later `.update(...)` on the same signal in the same function, or a `.set(...)` with anything other than the signal's own value.
- A change in a constructor, `ngOnChanges` or `ngOnInit`, which run before change detection reads the signal for that pass.
- A method call when the value is not an array, Map or Set: the type decides, and without a type the initial value must be an array literal or `new Map()`/`new Set()`.
- `computed`, `input` and `model` signals, which are not mutated through this rule.

## How to review or fix

Write a new value with `.set([...this.items(), item])` or `.update((items) => [...items, item])`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-signal-mutated-in-place": "off" }
}
```
