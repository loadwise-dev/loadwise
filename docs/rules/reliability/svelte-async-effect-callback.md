---
id: svelte-async-effect-callback
title: svelte-async-effect-callback
description: "An async Svelte $effect reads state after its first await, so the effect never re-runs when that state changes."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

An async callback passed to `$effect` or `$effect.pre` that reads a `$state`, `$state.raw`, `$derived` or `$derived.by` variable or class field (`count = $state(0)` in a class body, read as `this.count` or `store.count`) after its first `await`. Svelte tracks only what the effect reads synchronously, so it does not re-run when that state changes; the promise the callback returns is also not used as its teardown. Runes are recognised in Svelte component scripts and in `.svelte.js`/`.svelte.ts` modules, and only when the file does not declare a `$effect` or `$state` of its own.

Only a read that comes after the end of the callback's first unconditional `await` (or the iterable of its first `for await`) is reported. An `await` in one branch of an `if`, `?:`, `case`, loop body or `&&`/`||`/`??` does not count, but an `if` whose `then` and `else` branches both await counts from its end, and a `do` body counts because it runs at least once (unless it holds a `break` or `continue`); a callback that awaits only after its last reactive read is fine and stays quiet. The callback may be inline or a function passed by name (a function declaration or a `const`). Sources are recognised when declared in the same file; values imported from another module, destructured or made with `toRefs` are not followed. Reads inside nested functions, such as an `untrack` callback, and type-only references (`typeof count`) are not counted, and neither are writes (`x.value = ...`, `count++`, `user.profile.name = ...`) or in-place changes such as `items.push(...)`.

## How to review or fix

Read the state before the first `await` and run the async work in a function the effect calls, returning a teardown from the effect itself when one is needed.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "svelte-async-effect-callback": "off" }
}
```
