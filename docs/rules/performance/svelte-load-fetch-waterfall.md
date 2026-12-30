---
id: svelte-load-fetch-waterfall
title: svelte-load-fetch-waterfall
description: "A SvelteKit load function awaits independent GET requests in sequence."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: manual
---

## What it flags

The exported `load` function of a SvelteKit route module (`+page.ts`, `+page.server.ts`, `+layout.ts` or `+layout.server.ts` under `src/routes`, in a package that depends on `@sveltejs/kit`) awaits a GET request and then awaits another with a different, independent URL, so every navigation to the route waits for both round trips in a row. Requests go through the event's `fetch` (destructured as `{ fetch }` or read as `event.fetch`) or the global `fetch`. URLs must be fixed: an absolute URL, a path on the app's own origin such as `'/api/posts'`, or one built from a module-level base or route parameters; a URL or option that reads a value the function computed earlier (such as the first response's body) ties the requests together and is skipped. The same matching as `next-server-fetch-waterfall` applies otherwise. The finding appears with `--all-findings`.

The checker also recognizes a renamed binding such as `{ fetch: request }`, literal access through `event['fetch']`, and a direct alias such as `const request = event.fetch`. A different property renamed to `fetch` or an unrelated object's method does not count.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Start independent requests together, for example `const [posts, tags] = await Promise.all([fetch('/api/posts'), fetch('/api/tags')])`. Keep them sequential when one needs the other's result or must run after it. See the [SvelteKit loading data guide](https://svelte.dev/docs/kit/load).
