---
id: svelte-client-fetched-page-content
title: svelte-client-fetched-page-content
description: "A public SvelteKit page fetches the content it renders inside onMount, so the server HTML lacks it."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

The script of a SvelteKit page (`src/routes/**/+page.svelte`, in a package that depends on `@sveltejs/kit`) calls the global `fetch` (a GET: no options, or an options object literal with no spread and no `method`, or a literal `'GET'`) inside `onMount` from `svelte` and, in that request's promise chain or after its `await`, assigns a non-literal value to a top-level `let` (component state, including `$state`) that the markup reads in an expression. `onMount` runs only in the browser, so the server HTML holds none of that content: crawlers that do not run JavaScript, link previews and Google's first indexing pass see an empty page, and users wait for an extra round trip. Assignments of literal flags such as `loading = false`, assignments in a `catch` block or `.catch` callback, state named for a credential such as `csrfToken`, pages with a sibling `+page.ts`, `+page.js` or `+page.server` module (which already load data), pages under a layout or page module that sets `export const ssr = false`, and pages under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout` are skipped. The finding appears with `--include-contextual`, because content that does not need indexing can stay client-side.

A standalone `await fetch(...)` that discards its return value does not count as populating rendered state.

## How to review or fix

Move the request into a `load` function in `+page.ts` (or `+page.server.ts`) and render the result from `data`, so SvelteKit fetches it on the server and reuses the response in the browser. See the [SvelteKit loading data guide](https://svelte.dev/docs/kit/load).
