---
id: frontend-navigation-without-link
title: frontend-navigation-without-link
description: "An onClick handler only navigates to an internal path, so the element has no href crawlers can follow."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A JSX `onClick` whose inline handler does nothing but navigate to a literal same-site path (one starting with `/`): `router.push(path)` with `useRouter` from `next/navigation` or `next/router`, `navigate(path)` with `useNavigate` from React Router or `@solidjs/router`, `route(path)` from `preact-router`, `route(path)` or `location.route(path)` with `useLocation` from `preact-iso`, `location.assign(path)`, or an assignment to `window.location` or `location.href`. The element has no `href`, so crawlers never discover the target page and users cannot open it in a new tab. Handlers that do other work before navigating (saving, tracking, signing out), external or computed targets, `/api/` targets (actions and downloads), and `<a>`, `A` (the `@solidjs/router` link), `Link` and `NavLink` elements are left alone. A target under a signed-in or transactional segment such as `/account` or `/dashboard`, and navigation inside a package whose folder is named for a signed-in app such as `apps/dashboard` or `packages/admin`, appear only with `--all-findings`, because crawlers never reach them.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Render a `Link` from `next/link` or React Router, an `A` from `@solidjs/router` (a plain `<a href>` on Solid Router 2), or an `<a href>` with Preact routers, which handle its clicks themselves, styled as the original element, and keep `onClick` only for extra behavior.

Vue `router.push`, Angular `router.navigate` and SvelteKit `goto` in template click handlers are not checked yet: they need the template pass, which this rule does not read today. React Native has no crawlable URLs, so it does not apply there. See the [Google guidance on crawlable links](https://developers.google.com/search/docs/crawling-indexing/links-crawlable).
