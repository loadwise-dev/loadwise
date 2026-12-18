---
id: vue-watch-missing-cleanup
title: vue-watch-missing-cleanup
description: "A Vue mount hook starts a resource without an apparent matching cleanup."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A Vue `onMounted` or `mounted` hook starts a resource and the checker cannot find a matching release. For example, clearing another timer leaves the original interval running.

An empty unmount callback leaves the resource running. Register the resource release with `onUnmounted()`, `onBeforeUnmount()`, or `onScopeDispose()`.

For inline Composition API callbacks, assigning a flag or releasing another resource leaves the original resource running. The rule checks timers, global event listeners, sockets, observers and subscriptions. A helper whose implementation is unknown may perform the teardown, so its call keeps the rule quiet.

The Options API counts too: `defineComponent({ mounted() { ... } })` is flagged when no `beforeUnmount`, `unmounted`, `beforeDestroy` or `destroyed` hook may release what `mounted` starts. A teardown hook counts as releasing a resource when it calls that resource's release (such as `clearInterval` for a timer), calls a helper whose effect is unknown, or is a function the rule cannot read. A hook that only releases other kinds of resource, or calls nothing, does not count. A spread the rule cannot read, or one that replaces `mounted`, keeps the component quiet. A resource the mounted hook releases itself, such as `clearInterval(timer)` on its own timer, is not flagged.

`onMounted` counts when it is imported from `vue`, `@vue/runtime-core`, or Nuxt's `#imports` or `#app`, and when Nuxt auto-imports it: the name resolves to the global that Nuxt declares in `.nuxt/types/imports.d.ts`, so a Nuxt project must have run `nuxi prepare` (or a dev or build command). A function of that name the file declares itself does not count. The rule also reads `<script setup>` and `<script>` blocks of `.vue` components that the project's config includes.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vue-watch-missing-cleanup": "off" }
}
```
