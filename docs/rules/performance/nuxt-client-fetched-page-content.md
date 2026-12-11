---
id: nuxt-client-fetched-page-content
title: nuxt-client-fetched-page-content
description: "A public Nuxt page fetches the content it renders inside onMounted, so the server HTML lacks it."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

The `<script setup>` of a Nuxt page (`pages/**/*.vue`, or `app/pages/**/*.vue` in Nuxt 4, in a package that depends on `nuxt`) calls `$fetch` or the global `fetch` (a GET: no options, or an options object literal with no spread and no `method`, or a literal `'GET'`) inside `onMounted` and, in that request's promise chain or using its awaited response, stores a non-literal value into a top-level `ref` or `shallowRef` that the template reads. `onMounted` runs only in the browser, so the server HTML holds none of that content: crawlers that do not run JavaScript, link previews and Google's first indexing pass see an empty page, and users wait for an extra round trip. Writes of literal flags such as `loading.value = false`, writes in a `catch` block or `.catch` callback, refs named for a credential such as `csrfToken`, pages under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout`, and projects whose top-level `nuxt.config` option sets `ssr: false` are skipped. Nuxt's auto-imported `onMounted`, `ref` and `$fetch` are recognized without an import, since the generated `.nuxt` types are usually not checked in; a same-named function the project declares or imports from another package is not. The finding appears with `--include-contextual`, because content that does not need indexing can stay client-side.

Awaited responses can be used directly or through local const initializers. A later write of unrelated data stays quiet. State referenced only in a template event handler does not count as rendered content.

A page whose own route turns off server rendering is also skipped, when Loadwise can tell the route from the file path. It must be a leaf page: every path segment static (letters, digits, `_`, `.` or `-`, with `(group)` folders left out of the route), no `.client` or `.server` suffix, no folder of the same name holding child `.vue` pages (`index.vue` pages skip this check), and a top-level `definePageMeta` call, if any, must pass an object literal with no `path` or `alias`. The route is client-only when the most specific `routeRules` key in `nuxt.config` that matches it (the exact path, a `/prefix/**` pattern, `/*` or `/**`) sets the literal `ssr: false`. The rule reads the top-level `routeRules`, `$env.<envName>.routeRules` and, when `envName` is `production` (the default), `$production.routeRules`. When no matching key sets `ssr`, a top-level `defineRouteRules({ ssr: false })` call in the page's script also counts; a matching `ssr: true` in the config keeps the finding. The finding also stays when the config could change routing in ways the rule cannot read: an `extends`, `extensions`, `hooks`, `nitro` or `router` option, any `modules` entry, a spread or computed key in the config or its `routeRules`, a `$`-prefixed key other than `$production` and `$env` (such as `$development`), or a non-literal `envName` or `ssr` value. Matching uses the literal config keys and the file path, not the routes Nuxt resolves at build time.

## How to review or fix

Load the content in the page setup with `useFetch` or `useAsyncData`, which fetch on the server and hand the result to the client. See the [Nuxt data fetching guide](https://nuxt.com/docs/getting-started/data-fetching).
