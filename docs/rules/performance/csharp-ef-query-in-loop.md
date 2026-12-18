---
id: csharp-ef-query-in-loop
title: csharp-ef-query-in-loop
description: "An EF Core DbSet query executes for each loop key."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A terminal operation on an Entity Framework Core DbSet query inside a `foreach` loop where the query uses the current iteration value. In files importing Entity Framework Core, the rule recognizes declared `DbSet<T>` members and queries on fields or parameters whose type name ends in `DbContext`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Consider loading the matching keys in one query. Preserve ordering and any explicit behavior for missing rows.
