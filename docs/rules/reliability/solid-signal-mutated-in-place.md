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

The value of a `createSignal` from `solid-js` is changed in place through its getter: `items().push(item)` (also `pop`, `shift`, `unshift`, `splice`, `sort`, `reverse`, `fill`, `copyWithin`, and Map/Set `set`, `add`, `delete`, `clear`), `items()[0] = item`, `user().name = name`, `user().count++` or `delete user().name`, including changes nested below the value (`items()[0].tags.push(tag)`, `user().profile.name = name`). A nested change counts only while each step below the value is plain data (an array, Map, Set or a type the project declares), so `this.anchor.style.left = left` on a DOM element is not reported. An updater that changes the previous value and returns it, `setItems((items) => { items.push(item); return items; })`, is reported too. The signal compares values by reference, so nothing that reads it updates, even if the setter is then called with `items()`.

Not reported:

- Nested access through a computed getter that can return a copy of the stored value.
- A signal created with options that set `equals`, spread or pass a variable; options that only set `name` keep the default check and are reported.
- A later call in the same function that hands the setter a new value, such as `setItems([...items()])`. An inline updater or a stable local callback that directly returns its unchanged parameter, a setter given its paired getter or the getter's value, and a write skipped by a preceding `return` or `throw` do not count as notifications.
- A direct call after the mutation to a local function that does one notification. The call determines when the notification happens, including when the function declaration appears below a return. A function expression invoked immediately at the call site, as in `(() => setItems([...items()]))()`, counts the same way.
- Changes to a replacement value returned by an updater, such as an updater that assigns a new array to its parameter and then appends to it.
- A change made directly in the function that creates the signal, including an updater called there before the first render. Updater calls or body statements made unreachable by a preceding `return` or `throw` also stay quiet.
- A method call when the value is not an array, Map or Set: the type decides, and without a type the initial value must be an array literal or `new Map()`/`new Set()` (for a value nested below the signal, only the type decides).
- Stores (`createStore`, `produce`), whose proxies are meant to be changed through their setter.

A stable same-file setter updater passed by name also qualifies when it mutates its parameter directly and returns the same reference. A `this.method` updater qualifies only while the method is private and the class never assigns over it. A method a subclass can override counts as unknown, static ones included because a subclass replaces them for `this` inside an inherited static method. So does a method the class replaces, whether through `this.method = ...`, `this['method'] = ...` or an alias of `this`, and an updater that writes the signal before it mutates the value.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Set a new value, as in `setItems([...items(), item])`, or keep mutable collections in a store.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "solid-signal-mutated-in-place": "off" }
}
```
