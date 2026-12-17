---
id: frontend-render-blocking-script
title: frontend-render-blocking-script
description: "A script src in the document head is not async, deferred or a module, so it blocks parsing and first paint until it downloads and runs."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A `<script src="...">` without `async`, `defer` or `type="module"` in the document head:

- JSX rendered inside `<head>`, the `next/head` component or the `next/document` `Head` component (React, Next.js, Preact, Solid);
- the `<head>` of an HTML app shell: any `index.html` (Vite apps for Vue, Svelte, Solid, Preact and Lit, Angular's `src/index.html`, Create React App's `public/index.html`) and SvelteKit's `src/app.html`;
- a Svelte `<svelte:head>` block.

The browser stops parsing the HTML at a classic script in the head and paints nothing until the script has downloaded and run, so a slow third-party host delays every page load.

Scripts at the end of `<body>`, `next/script` components, scripts whose `type` is not JavaScript (such as `application/ld+json`), `noModule` scripts (which browsers that support modules never load), scripts whose `src` is empty, `null` or `undefined`, elements with spread attributes and scripts whose `async` or `defer` is a computed value such as `async={isProd}` are not reported. This includes Svelte expressions such as `src={""}`, `src={null}` and `src={undefined}`. In HTML, the presence of `async`, `defer` or `nomodule` turns the flag on. Svelte omits those attributes when their expression is the literal `false`, so a script with `async={false}` can still block rendering. Scripts inside `<noscript>` or `<template>` are skipped. Other `.html` files, such as Angular component templates or server-side page templates, are not read by the performance scan, and Vue `useHead({ script })` and Nuxt `app.head.script` entries are not checked.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add `defer` when the script must run in document order after parsing, or `async` when it is independent. In Next.js, load third-party scripts with `next/script` and `strategy="afterInteractive"` or `"lazyOnload"`. Keep a blocking script only when the page cannot render correctly before it runs, such as a theme or consent snippet that must apply before first paint, and prefer inlining such a small snippet.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "frontend-render-blocking-script": "off" }
}
```
