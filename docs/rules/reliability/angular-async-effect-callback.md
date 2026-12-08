---
id: angular-async-effect-callback
title: angular-async-effect-callback
description: "An async Angular effect() reads a signal after its first await, so the effect never re-runs when it changes."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

An async callback passed to `effect()` from `@angular/core` that reads a signal (`signal`, `computed`, `linkedSignal`, `input`, `input.required` or `model`, as a local or as `this.name()`) after its first `await`. Angular tracks only the signals read synchronously, so the effect does not re-run when that signal changes.

Only a read that comes after the end of the callback's first unconditional `await` (or the iterable of its first `for await`) is reported. An `await` in one branch of an `if`, `?:`, `case`, loop body or `&&`/`||`/`??` does not count, but an `if` whose `then` and `else` branches both await counts from its end, and a `do` body counts because it runs at least once (unless it holds a `break` or `continue`); a callback that awaits only after its last reactive read is fine and stays quiet. The callback may be inline or a function passed by name (a function declaration or a `const`). Sources are recognised when declared in the same file; values imported from another module, destructured or made with `toRefs` are not followed. Reads inside nested functions, such as an `untrack` callback, and type-only references (`typeof count`) are not counted, and neither are writes (`x.value = ...`, `count++`, `user.profile.name = ...`) or in-place changes such as `items.push(...)`.

## How to review or fix

Read the signals before the first `await` and pass the values to the async work, or load the data with `resource()` or `rxResource()`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-async-effect-callback": "off" }
}
```
