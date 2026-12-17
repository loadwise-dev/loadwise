---
id: nuxt-sitewide-noindex
title: nuxt-sitewide-noindex
description: "A Nuxt config marks every route noindex unconditionally."
checker: performance
group: "Source checks"
impact: high
fixable: manual
---

## What it flags

In a package that depends on `nuxt`, the `nuxt.config` at the package root (`defineNuxtConfig({ ... })` or a plain exported object) sets, outside any condition, one of: an `app.head.meta` entry `{ name: 'robots' }` (or `googlebot`) whose literal `content` has a `noindex` or `none` directive; a `routeRules['/**']` rule with `robots: false` or a noindex string (read by the `@nuxtjs/robots` module); or `site: { indexable: false }` (these two only when the package depends on `@nuxtjs/robots` or `@nuxtjs/seo`, the modules that read them). Every route then tells search engines not to index it, which usually means a staging setting reached production. Values behind a ternary, `&&` or `if`, values computed from the environment, applicable production overrides of the same setting, and route rules for narrower paths are left alone. The finding appears with `--all-findings`, because private and internal apps noindex on purpose.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Confirm whether the deployment is meant to appear in search. If it is, drive indexing from the environment, for example `site: { indexable: process.env.NUXT_ENV === 'production' }`, or limit the rule to the routes that must stay hidden. See the [Nuxt Robots documentation](https://nuxt.com/modules/robots).
