---
id: vue-async-effect-callback
title: vue-async-effect-callback
description: "An async Vue watchEffect reads a ref after its first await, so the watcher never re-runs when it changes."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

An async callback passed to `watchEffect`, `watchPostEffect` or `watchSyncEffect` (imported from `vue`, `@vue/runtime-core`, Nuxt's `#imports`/`#app`, or auto-imported by Nuxt) that reads a `ref`, `shallowRef`, `computed`, `customRef` or `toRef` value (`x.value`), or a property of a `reactive`/`shallowReactive` object, after its first `await`. Vue tracks only what the callback reads synchronously, so the watcher does not re-run when that value changes.

`watch(source, async () => ...)` is not reported: its sources are explicit.

Only a read that comes after the end of the callback's first unconditional `await` (or the iterable of its first `for await`) is reported. An `await` in one branch of an `if`, `?:`, `case`, loop body or `&&`/`||`/`??` does not count, but an `if` whose `then` and `else` branches both await counts from its end, and a `do` body counts because it runs at least once (unless it holds a `break` or `continue`); a callback that awaits only after its last reactive read is fine and stays quiet. The callback may be inline or a function passed by name (a function declaration or a `const`). Sources are recognised when declared in the same file; values imported from another module, destructured or made with `toRefs` are not followed. Reads inside nested functions, such as an `untrack` callback, and type-only references (`typeof count`) are not counted, and neither are writes (`x.value = ...`, `count++`, `user.profile.name = ...`) or in-place changes such as `items.push(...)`.

## How to review or fix

Read the refs before the first `await`, or use `watch()` with explicit sources.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vue-async-effect-callback": "off" }
}
```
