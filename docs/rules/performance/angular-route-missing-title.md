---
id: angular-route-missing-title
title: angular-route-missing-title
description: "An Angular route renders a page without a title while other routes in the same table set one."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

An entry of an Angular route table (an array annotated `Routes` or `Route[]` from `@angular/router`, checked with `satisfies Routes`, or passed straight to `provideRouter`, `RouterModule.forRoot` or `RouterModule.forChild`) that renders a page (`component` or `loadComponent`, no `children`) but sets no `title`, while at least one other route in the same table sets one. Angular's title strategy uses the deepest `title` on the active route branch and leaves the document title alone when there is none, so navigating to this route keeps the previous page's title in the tab, history and bookmarks, and a server-rendered response carries no title of its own. Routes under a parent that sets a `title`, redirects, `loadChildren` entries, secondary outlets, the `**` wildcard, entries with a `data` object (a custom title strategy may read it) or a spread, and paths under signed-in or transactional segments such as `dashboard`, `account`, `settings`, `admin`, `login` or `checkout` are skipped. Inline child tables and same-file const child tables inherit their parent route's title and path. A table where no route sets a title is left alone, since that app names its pages another way, such as the `Title` service in each component.

## How to review or fix

Add `title: 'Page name'` to the route, or a title resolver (`title: resolveProductTitle`) for dynamic pages. See the [Angular routing guide](https://angular.dev/guide/routing).
