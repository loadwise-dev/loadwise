---
id: nuxt-missing-route-metadata
title: nuxt-missing-route-metadata
description: "A Nuxt page sets no title, and no app.vue, layout, plugin or nuxt.config sets one site-wide."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A Nuxt page (`pages/**/*.vue`, or `app/pages/**/*.vue` in Nuxt 4, in a package that depends on `nuxt`) whose script supplies no title through `useHead`, `useHeadSafe`, `useSeoMeta`, `useServerHead`, `useServerHeadSafe`, `useServerSeoMeta` or `useContentHead` and whose template renders no `<Title>` or `<Head>` component and no component named like `Seo`, `Meta`, `Head` or `Title`. The rule also checks `app.vue`, plugins, the default or statically selected layout, and `app.head` in `nuxt.config` for a title. A configured SEO module such as `@nuxtjs/seo` can supply a site-wide title. The route is then served without a `<title>`, and search results show text the search engine picks from the page. Pages that only render `<NuxtPage>` (a parent of nested routes), pages under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout`, and components outside `pages/` are skipped. Named imports of Nuxt head composables also count under an alias. A title supplied through `definePageMeta` is route data until a page or shared shell uses it to set the document title. Only pages with a `<script>` block are checked.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Call `useSeoMeta({ title, description })` in the page, or set `app.head.titleTemplate` (with a default title) in `nuxt.config` or `useHead({ titleTemplate })` in `app.vue`. See the [Nuxt SEO and meta guide](https://nuxt.com/docs/getting-started/seo-meta).
