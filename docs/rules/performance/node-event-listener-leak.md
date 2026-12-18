---
id: node-event-listener-leak
title: node-event-listener-leak
description: "An event listener is registered inside a repeated or per-request context without matching cleanup."
checker: performance
group: "Source checks"
impact: high
fixable: manual
---

## What it flags

`.on()`, `.addListener()`, or `.addEventListener()` is registered in a request handler, loop, or lifecycle hook without cleanup.

The lifecycle hooks are `useEffect`, `useLayoutEffect`, `onMounted` and `onBeforeMount` (matched by name), `onMount` imported from `svelte`, `onMount`, `createEffect` and `createRenderEffect` imported from `solid-js`, and Svelte's `$effect` rune in `.svelte.ts` and `.svelte.js` modules. A removal anywhere in the hook, including in the cleanup function it returns, counts, and so does one in an `onBeforeUnmount`, `onUnmounted`, Svelte `onDestroy` or Solid `onCleanup` callback in the enclosing function. A listener on a `const` that a Svelte or Solid hook creates with `new` (such as `new EventTarget()`) and only calls its own methods on is not reported, because the target and its listeners become unreachable when the hook returns. Angular and Lit class hooks are not modeled here; `angular-missing-cleanup` and `lit-missing-cleanup` report global listeners they never remove.

React Native and Expo emitters return a subscription instead of taking a remover: `const subscription = AppState.addEventListener('change', onChange)` is accepted when the same scope calls `subscription.remove()`.

Use `--all-findings` to review cases where cleanup looks likely but depends on the library or component lifecycle.

- A synchronous React effect or Svelte mount hook uses the result of `.on()` as a disposer. Verify that calling it actually unsubscribes the listener. An ordinary Node emitter that returns itself still needs explicit removal.
- Vue's `onMounted` reads an element from a ref and `onUnmounted` removes the same event and handler through that ref. Check whether the ref still points to the original element at unmount.
- A loop visits `stdout` and `stderr` once each on a locally spawned child process. Repeating the same pipe or using a child shared across calls keeps the warning.

For example, calling `sharedSocket.on('close', handler)` on every iteration accumulates handlers on the same socket. The rule recognizes cases where each iteration creates its own Node.js socket. It also recognizes a registry's bulk registration method forwarding caller-supplied listeners to its own registration method with a corresponding removal API.

Inside a request handler, a listener on a local stream is accepted when the handler first arranges to destroy the stream. The stream must be a `const` declared directly in the handler body and set from a call or an `await`ed call, such as `fs.createReadStream(path)`. This stream exception does not apply to listeners inside a loop or lifecycle hook; the hook cases below have their own rules.

A statement between the declaration and the listener must destroy the stream when the request ends. It can be `req.once('close', () => stream.destroy())`, the same on `res`, or `req.once('aborted', ...)`. It can also be a project helper call such as `onClose(res, () => stream.destroy())`, either as a statement or as an `if` condition, as in `if (onClose(res, () => stream.destroy()))`. The first argument must be the request or response. The helper's first parameter must subscribe to `close` or `aborted` with `on`, `once` or `addListener`, in a callback that calls the helper's second parameter.

The listener must be its own statement in the handler body. Chained calls count, as in `stream.on('error', onError).pipe(res)`. Every other use of the stream must be an `on`, `addListener`, `once`, `destroy` or `pipe` call.

For DOM elements, a render function can map its data to elements it creates with `document.createElement` and then give each element one listener in a single loop. The rule accepts that when the list is only iterated afterwards. Elements from a shared list, a list that is also modified, or a loop nested in another loop keep their finding. Elements returned by other calls are not assumed to be fresh.

A loop over a `static readonly` class property holding an array literal of string or unsigned number literals in the same file, such as `for (const signal of this.signals)` with `static readonly signals = ['SIGTERM', 'SIGINT']`, is treated as a fixed list rather than a repeating loop when every other reference in that file only iterates it. Only that file is checked. A static property without `readonly`, a list built by a call, or a list that the same file also modifies (`this.signals.push(...)`) keeps the finding.

Inside a lifecycle hook callback (`useEffect`, `useLayoutEffect`, `onMounted` or `onBeforeMount`, matched by name), a listener added to a `const` declared in the callback is accepted when an earlier statement in the same block stores it in a ref, such as `scrollerRef.value = scroller`, and an `onBeforeUnmount` or `onUnmounted` callback in the same function removes the same event and handler from that ref (`scrollerRef.value.removeEventListener('scroll', onScroll)`). Every plain `=` assignment to the ref in the enclosing function must store that same variable. A store made only inside a condition, a different `=` assignment anywhere in that function, a different event, or an inline handler keeps the finding. A compound assignment to the ref, such as `ref.value &&= other`, `||=` or `??=`, also keeps the finding. `ref['value']` and `ref.value` count as the same ref, and a write to a same-named binding declared in a nested function does not count.

Inside a `useEffect` or `useLayoutEffect` callback (matched by name), a listener on a fresh `const node = new Shape({ name })` is accepted when the node is added to a container with `container.add(node)` and the effect returns a cleanup function that destroys it by name. The name must be a string literal or a `const`. The effect must return the cleanup function as a top-level statement of its body, with any other `return` placed before the node is created. The cleanup must loop over `container.find('.name')` with `for…of` (any of `const`, `let` or `var`), on the same container with a matching selector, and call `item.destroy()` as a direct statement of the loop body, directly or through a local `const` helper called with no arguments. A `continue`, `break` or `return` anywhere in the loop body keeps the finding, and so does a `throw` unless a `try`/`catch` inside the loop body catches it.

A `this.on()`, `this.addListener()` or `this.addEventListener()` call inside a class method, constructor or accessor is not reported when the class has no `extends` clause and declares a method with a body of the same name (static or instance, matching the calling member). That call goes to the class's own registry, not an event emitter. The check is by method name only. For classes with an `extends` clause, the usual listener checks apply.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "node-event-listener-leak": "off" }
}
```
