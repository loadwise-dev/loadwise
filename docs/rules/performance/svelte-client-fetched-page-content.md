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

The script of a SvelteKit page (`src/routes/**/+page.svelte`, in a package that depends on `@sveltejs/kit`) calls the global `fetch` (a GET: no options, or an options object literal with no spread and no `method`, or a literal `'GET'`) inside `onMount` from `svelte` and, in that request's promise chain or using its awaited response, assigns a non-literal value to a top-level `let` (component state, including `$state`) that the markup reads in an expression. `onMount` runs only in the browser, so the server HTML holds none of that content: crawlers that do not run JavaScript, link previews and Google's first indexing pass see an empty page, and users wait for an extra round trip. Assignments of literal flags such as `loading = false`, assignments in a `catch` block or `.catch` callback, state named for a credential such as `csrfToken`, state initialized from server data, pages whose effective exported `ssr` option is the literal `false`, and pages under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout` are skipped. The finding appears with `--all-findings`, because content that does not need indexing can stay client-side.

Awaited responses can be used directly or through local const initializers. A later write of unrelated data stays quiet. State referenced only in a template event handler does not count as rendered content. Page options override layout options, and the nearest layout takes precedence over its ancestors. On pages that render server data, a live count displayed through a collection's `.length` is treated as supplemental.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Move the request into a `load` function in `+page.ts` (or `+page.server.ts`) and render the result from `data`, so SvelteKit fetches it on the server and reuses the response in the browser. See the [SvelteKit loading data guide](https://svelte.dev/docs/kit/load).
