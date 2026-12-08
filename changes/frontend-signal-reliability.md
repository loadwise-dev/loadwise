---
section: Added
---

Eight reliability rules bring the React effect and state checks to signal frameworks. `solid-async-effect-callback`, `angular-async-effect-callback`, `vue-async-effect-callback` and `svelte-async-effect-callback` report an async `createEffect`, `effect()`, `watchEffect` or `$effect` that reads a signal, ref or rune state after its first `await`, where the framework no longer tracks it. `solid-signal-mutated-in-place`, `angular-signal-mutated-in-place` and `lit-state-mutated-in-place` report a signal value or Lit `@state`/`@property` field changed in place with no fresh value written afterwards, and `solid-effect-writes-read-signal` reports a Solid effect that sets a signal it reads on every run.
