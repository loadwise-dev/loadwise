---
id: next-server-fetch-waterfall
title: next-server-fetch-waterfall
description: "A Next.js page, layout or Pages Router data function awaits independent GET requests in sequence."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: manual
---

## What it flags

Two consecutive built-in `fetch` GET calls to distinct absolute URLs (a string or template starting with `http://` or `https://`, or a template starting with a substitution such as `${base}`) that do not read a value computed earlier in the same function, where the second request starts only after the first completes. Loadwise checks the default export of an App Router `page` or `layout` server file, and `getServerSideProps` or `getStaticProps` in a Pages Router page. The finding appears with `--all-findings`.

A first request chained with `.then()` stays independent only when its callback cannot change what the next request reads. A callback is treated as dependent when it assigns, increments or calls anything declared outside itself, or writes through a local name that may point at outer state. That includes a `const` whose value or destructuring default reads an outer name (`const headers = request.headers`). A named callback is read through its declaration in the file, and one that cannot be read counts as dependent. A statement that only reads the previous response's body is skipped unless its destructuring pattern has a default or key that may call, write or wait.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check that the requests may start together. Preserve required authorization, ordering, abort behavior and error handling. See the [Next.js guide to parallel data fetching](https://nextjs.org/docs/app/getting-started/fetching-data#parallel-data-fetching).
