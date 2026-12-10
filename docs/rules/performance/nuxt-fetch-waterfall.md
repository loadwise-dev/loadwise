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

The top level of a Vue component's `<script setup>`, in a package that depends on `nuxt`, awaits a `useFetch` or `useAsyncData` call and then awaits another whose arguments read nothing declared between the two, so server rendering waits for the first round trip before starting the second. Calls with `lazy: true`, `server: false`, `immediate: false`, or dynamic values for those keys, options passed as a variable or with a spread, and calls separated by any other awaited step are skipped. `useFetch` and `useAsyncData` must be Nuxt's: imported from `#imports`, `#app` or `nuxt/app`, or auto-imported (an unresolved name, or one only declaration files declare), so the `useFetch` of `@vueuse/core` is not reported. The finding appears with `--include-contextual`.

## How to review or fix

Fetch independent data in one call, for example `useAsyncData('home', () => Promise.all([$fetch('/api/posts'), $fetch('/api/tags')]))`, or start the calls together with `Promise.all`. Keep them sequential when the second request needs the first one's result or must run after it. See the [Nuxt data fetching guide](https://nuxt.com/docs/getting-started/data-fetching).
