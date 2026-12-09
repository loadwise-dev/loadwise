---
id: svelte-missing-route-metadata
title: svelte-missing-route-metadata
description: "A SvelteKit page and every layout above it write no <title> in <svelte:head>."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A SvelteKit page (`src/routes/**/+page.svelte`, in a package that depends on `@sveltejs/kit`) whose markup has no `<title>` inside `<svelte:head>` and renders no component named like `Seo`, `Meta`, `Head` or `Title` (such as `<MetaTags>` from `svelte-meta-tags`), where no `+layout.svelte` between it and `src/routes` does either. The route is then served without a `<title>`, and search results show text the search engine picks from the page. Pages under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout` (route groups such as `(admin)` count by their inner name) are skipped. Only pages with a `<script>` block are checked, since the analysis reads a page through its script.

## How to review or fix

Add `<svelte:head><title>…</title><meta name="description" content="…" /></svelte:head>` to the page, or a title in a layout built from `page.data` that each page's `load` fills. See the [SvelteKit SEO guide](https://svelte.dev/docs/kit/seo).
