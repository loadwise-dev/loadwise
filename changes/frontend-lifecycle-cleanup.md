---
section: Added
---

- `angular-missing-cleanup`, `svelte-missing-cleanup`, `solid-missing-cleanup` and `lit-missing-cleanup` report a lifecycle hook that starts a timer, socket, observer, subscription or global listener that nothing releases: Angular component and directive constructors and init hooks, Svelte `onMount` and the `$effect` rune in `.svelte.ts` modules (including store subscriptions whose unsubscriber is dropped), Solid `onMount`, `createEffect` and `createRenderEffect` without `onCleanup`, and Lit `connectedCallback` and `firstUpdated` without `disconnectedCallback`. Angular also covers `Renderer2.listen('window' | 'document' | 'body', ...)` whose unlisten function is dropped. A handle that anything else reads counts as released.
- `interval-not-cleared` now reads Angular, Svelte and Solid files, leaving timers in their lifecycle hooks to the new rules and skipping Angular services provided in `root` or `platform`.
- `node-event-listener-leak` reads Svelte and Solid mount hooks through their imports, with `onDestroy` and `onCleanup` as teardown, and accepts `subscription.remove()` as the cleanup of React Native and Expo emitters such as `AppState.addEventListener`.
- `react-missing-cleanup` reads React Native `setInterval`, which is not a lib.dom global.
