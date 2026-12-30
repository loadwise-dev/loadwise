---
id: nuxt-fetch-waterfall
title: nuxt-fetch-waterfall
description: "A Nuxt component awaits independent useFetch or useAsyncData calls in sequence during setup."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: manual
---

## What it flags

The top level of a Vue component's `<script setup>`, in a package that depends on `nuxt`, awaits a `useFetch` or `useAsyncData` read and then awaits another independent read. Server rendering waits for the first round trip before starting the second. The check follows the first response through local variables, destructuring, query properties and local URL functions. An unrelated declaration between requests leaves them independent. Writes, including methods inherited from a `Request`, are skipped. Calls with `lazy: true`, `server: false`, `immediate: false`, or dynamic values for those keys, options passed as a variable or with a spread, and calls separated by any other awaited step are skipped. `useFetch` and `useAsyncData` must be Nuxt's: imported from `#imports`, `#app` or `nuxt/app`, or auto-imported (an unresolved name, or one only declaration files declare), so the `useFetch` of `@vueuse/core` is not reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Fetch independent data in one call, for example `useAsyncData('home', () => Promise.all([$fetch('/api/posts'), $fetch('/api/tags')]))`, or start the calls together with `Promise.all`. Keep them sequential when the second request needs the first one's result or must run after it. See the [Nuxt data fetching guide](https://nuxt.com/docs/getting-started/data-fetching).
