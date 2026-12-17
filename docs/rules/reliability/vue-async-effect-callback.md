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

Only a read that comes after the end of the callback's first unconditional `await` (or the iterable of its first `for await`) is reported. An `await` in one branch of an `if`, `?:`, `case`, loop body or `&&`/`||`/`??` does not count, but when both branches of an `if` await, reads can count after the pause in either branch and after the whole `if`. A `do` body counts when no `break` or `continue` can leave that body. A jump confined to a nested loop or switch does not block the finding. A pause that an explicit `throw` can skip by reaching an enclosing `catch` does not count. The callback may be inline or a function passed by name (an unreassigned function declaration or a `const`). Sources are recognised when declared in the same file; values imported from another module, destructured or made with `toRefs` are not followed. Reads inside nested functions, such as an `untrack` callback, and type-only references (`typeof count`) are not counted, and neither are writes (`x.value = ...`, `count++`, `user.profile.name = ...`) or in-place changes such as `items.push(...)`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Read the refs before the first `await`, or use `watch()` with explicit sources.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vue-async-effect-callback": "off" }
}
```
