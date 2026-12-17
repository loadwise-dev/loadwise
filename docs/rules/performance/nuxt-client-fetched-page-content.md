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

The `<script setup>` of a Nuxt page (`pages/**/*.vue`, or `app/pages/**/*.vue` in Nuxt 4, in a package that depends on `nuxt`) calls `$fetch` or the global `fetch` (a GET: no options, or an options object literal with no spread and no `method`, or a literal `'GET'`) inside `onMounted` and, in that request's promise chain or using its awaited response, stores a non-literal value into a top-level `ref` or `shallowRef` that the template reads. `onMounted` runs only in the browser, so the server HTML holds none of that content: crawlers that do not run JavaScript, link previews and Google's first indexing pass see an empty page, and users wait for an extra round trip. Writes of literal flags such as `loading.value = false`, writes in a `catch` block or `.catch` callback, refs named for a credential such as `csrfToken`, pages under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout`, and projects whose top-level `nuxt.config` option sets `ssr: false` are skipped. Nuxt's auto-imported `onMounted`, `ref` and `$fetch` are recognized without an import, since the generated `.nuxt` types are usually not checked in; a same-named function the project declares or imports from another package is not. The finding appears with `--all-findings`, because content that does not need indexing can stay client-side.

Awaited responses can be used directly or through local const initializers. A later write of unrelated data stays quiet. State referenced only in a template event handler does not count as rendered content.

Loadwise first checks project-wide SSR. An unknown setting, such as a global `ssr` value that Loadwise cannot evaluate or an `envName` defined by a getter, prevents the rule from reporting. For environment selection, Loadwise uses a statically resolved string `envName` and otherwise defaults to `production` when it can read the property but finds no string literal.

The route-level exemption applies when Loadwise can infer a static leaf route from the file path. Static segments use letters, digits, `_`, `.` or `-`, and `(group)` folders are omitted from the route. The page cannot have a `.client` or `.server` suffix or a folder of the same name containing child `.vue` pages. The child-page check is skipped for `index.vue`. When present, a top-level `definePageMeta` call must pass an object literal without a `path` or `alias` override.

Loadwise reads top-level `routeRules`, `$production.routeRules` in production, and `$env.<envName>.routeRules`, in that order. Later entries replace earlier entries for the same pattern. For each inferred route, Loadwise checks the exact path, matching `/prefix/**` patterns from longest to shortest, then `/*` and `/**`. It skips matches without an `ssr` field and uses the first setting it finds. A statically known `false` exempts the page. A known `true` or an unreadable setting keeps the page eligible for a finding. Values in nonmatching rule bodies do not affect the result. Literal computed keys like `['/catalog']` are recognized. Spreads or keys that Loadwise cannot resolve in the config or a relevant `routeRules` map prevent the route exemption. So do routing options such as `extends`, `extensions`, `hooks`, `nitro` or `router`, nonempty or unreadable `modules`, and top-level environment keys such as `$development` outside the recognized `$production` and `$env` forms.

If no matching config rule sets SSR and the route can be resolved, Loadwise also treats a top-level `defineRouteRules({ ssr: false })` call as an exemption when it can establish that [`experimental.inlineRouteRules` is enabled](https://nuxt.com/docs/4.x/api/utils/define-route-rules). A missing, disabled, or unreadable setting leaves the page eligible for a finding.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Load the content in the page setup with `useFetch` or `useAsyncData`, which fetch on the server and hand the result to the client. See the [Nuxt data fetching guide](https://nuxt.com/docs/getting-started/data-fetching).
