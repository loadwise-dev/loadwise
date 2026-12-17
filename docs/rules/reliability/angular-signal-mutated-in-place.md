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

The value of a writable `signal()` from `@angular/core` is changed in place through its getter: `this.items().push(item)` (also `pop`, `shift`, `unshift`, `splice`, `sort`, `reverse`, `fill`, `copyWithin`, and Map/Set `set`, `add`, `delete`, `clear`), `this.items()[0] = item` `this.user().name = name` or `this.user().count++`, including changes nested below the value (`this.items()[0].tags.push(tag)`), and an `update` whose updater changes the previous value and returns it (`this.items.update((items) => { items.push(item); return items; })`). A nested change counts only while each step below the value is plain data (an array, Map, Set or a type the project declares), so `this.anchor.style.left = left` on a DOM element is not reported. Signals compare values with `Object.is`, so templates, `computed` and effects that read the signal are not notified, even if `.set(this.items())` follows. Angular removed `mutate()` in v17, so there is no in-place update API.

Not reported:

- Nested access through a computed getter that can return a copy of the stored value.
- A signal created with custom equality, spread options or an options variable. Options that set only `debugName` or explicitly set `equal: undefined` keep the default comparator.
- A later `.update(...)` or `.set(...)` on the same signal in the same function can notify readers. An inline updater or a stable local callback that directly returns its unchanged parameter, a setter given the signal's own value, and a write skipped by a preceding `return` or `throw` do not count as notifications. A function expression invoked immediately at the call site, as in `(() => this.items.set([...this.items()]))()`, does count.
- Changes to a replacement value returned by an updater, such as an updater that assigns a new array to its parameter and then appends to it.
- A change in a constructor, `ngOnChanges` or `ngOnInit`, including an updater called there before change detection reads the signal for that pass. Updater calls or body statements made unreachable by a preceding `return` or `throw` also stay quiet.
- A method call when the value is not an array, Map or Set: the type decides, and without a type the initial value must be an array literal or `new Map()`/`new Set()` (for a value nested below the signal, only the type decides).
- `computed`, `input` and `model` signals, which are not mutated through this rule.

A stable same-file updater passed by name also qualifies when it mutates its parameter directly and returns the same reference. A `this.method` updater qualifies only while the method is private and the class never assigns over it. A method a subclass can override counts as unknown, static ones included because a subclass replaces them for `this` inside an inherited static method. So does a method the class replaces, whether through `this.method = ...`, `this['method'] = ...` or an alias of `this`, and an updater that writes the signal before it mutates the value.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Write a new value with `.set([...this.items(), item])` or `.update((items) => [...items, item])`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-signal-mutated-in-place": "off" }
}
```
