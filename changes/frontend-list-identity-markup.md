---
section: Added
---

- Performance rules `svelte-each-missing-key` and `svelte-index-as-key` report a Svelte `{#each}` block without a key, or keyed by its own index, whose rows hold a form control, a two-way binding or a transition, so that typed text and bound state no longer move to another item when the list changes.
- Performance rule `vue-index-as-key` reports a `v-for` keyed by its index whose row holds a form control, a `v-model` or a transition. It keeps numeric ranges declared as integer constants in Vue script setup quiet when their names are visible from the loop.
- Performance rule `angular-track-by-index` reports an Angular `@for` block that tracks by `$index` over a list that is not a literal, when its rows hold a form control, a form binding or an animation.
- The performance scan reads `.svelte` components and HTML app shells (`index.html`, SvelteKit's `src/app.html`), including projects without a TypeScript or JavaScript config. `frontend-render-blocking-script` reports a classic `<script src>` in their `<head>` or in a Svelte `<svelte:head>`.
