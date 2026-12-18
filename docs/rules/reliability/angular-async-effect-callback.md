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

Only a read that comes after the end of the callback's first unconditional `await` (or the iterable of its first `for await`) is reported. An `await` in one branch of an `if`, `?:`, `case`, loop body or `&&`/`||`/`??` does not count, but when both branches of an `if` await, reads can count after the pause in either branch and after the whole `if`. A `do` body counts when no `break` or `continue` can leave that body. A jump confined to a nested loop or switch does not block the finding. A pause that an explicit `throw` can skip by reaching an enclosing `catch` does not count. The callback may be inline or a function passed by name (an unreassigned function declaration or a `const`). Sources are recognised when declared in the same file; values imported from another module, destructured or made with `toRefs` are not followed. Reads inside nested functions, such as an `untrack` callback, and type-only references (`typeof count`) are not counted, and neither are writes (`x.value = ...`, `count++`, `user.profile.name = ...`) or in-place changes such as `items.push(...)`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Read the signals before the first `await` and pass the values to the async work, or load the data with `resource()` or `rxResource()`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-async-effect-callback": "off" }
}
```
