---
section: Changed
---

- Reliability rule `solid-effect-writes-read-signal` now also reports block-bodied updaters, reads made inside the setter's updater, returned setter calls, boolean toggles (`setReady(!ready())`), writes through a `createMemo` that changes with the signal, the Solid 1.x `createEffect(fn, initialValue)` shape and effects passed by name, and no longer treats a `throw` caught by its own `try` as skipping the write.
- The async effect rules (`solid-`, `angular-`, `vue-` and `svelte-async-effect-callback`) now count an `if` whose branches both await and a `do` body as a guaranteed pause, read effects passed by name, and `svelte-async-effect-callback` also reads `$state` class fields.
- `solid-signal-mutated-in-place`, `angular-signal-mutated-in-place` and `lit-state-mutated-in-place` now report changes nested below the value (`items()[0].tags.push(tag)`, `this.user.profile.name = name`), updaters that change and return the previous value, signals whose options only set a name, a Lit change after `super.update()` in `update()` and same-reference Lit reassignment, and no longer count a notification placed after a `return` or `throw`.

- Signal checks now distinguish reads in Solid setter updaters from deferred callback reads, use the correct memo options argument, and account for branch-local pauses, caught throws and nested loop jumps. Mutation checks require plain-data evidence on nested paths, respect lifecycle and fresh writes around updater calls, and ignore the lexical position of Lit renders inside nested callbacks.

Signal effect rules keep named callbacks quiet when the declaration can be reassigned.
