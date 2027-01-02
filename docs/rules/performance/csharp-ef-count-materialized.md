---
id: csharp-ef-count-materialized
title: csharp-ef-count-materialized
description: "An EF Core DbSet is materialized solely to count its rows."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A C# EF Core query materializes rows into a list or array immediately before reading its count. In files importing Entity Framework Core, the rule recognizes declared `DbSet<T>` members and queries on fields or parameters whose type name ends in `DbContext`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `Count()` or `CountAsync()` directly on the query so the database can return a count without transferring the rows. Preserve cancellation by replacing `(await orders.ToListAsync(ct)).Count` or `(await orders.ToArrayAsync(ct)).Length` with `await orders.CountAsync(ct)`.
