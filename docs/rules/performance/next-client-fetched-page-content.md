---
id: next-client-fetched-page-content
title: next-client-fetched-page-content
description: "A public Next.js page fetches the content it renders inside useEffect, so the server HTML lacks it."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

The default-exported component of a Next.js page (an App Router `page` marked `'use client'`, or a Pages Router page with no `getStaticProps`, `getServerSideProps` or `getInitialProps`) calls the global `fetch` (a GET: no options, or an options object literal with no spread and no `method`, or a literal `'GET'`) inside a React `useEffect` and, inside that fetch's `.then`/`.catch`/`.finally` callbacks or through an awaited response used by the stored value in the same function, stores a non-literal value in `useState` state that its JSX renders. The server HTML therefore holds none of that content: crawlers that do not run JavaScript, link previews and Google's first indexing pass see an empty page, and users wait for an extra round trip. Effects that only set flags such as `setLoading(false)`, setters called from a `catch` block or `.catch` callback (an error message), state named for a credential such as `hmacSession` or `csrfToken`, and routes under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout`, are skipped. The finding appears with `--all-findings`, because content that does not need indexing can stay client-side.

Awaited responses can be used directly or through local const initializers. A later write of unrelated data stays quiet.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Fetch the content on the server: make the page an async Server Component and move the interactive part into a client child, or use `getStaticProps` or `getServerSideProps` in the Pages Router. See the [Next.js data fetching guide](https://nextjs.org/docs/app/getting-started/fetching-data).
