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

## How to review or fix

Consider loading the matching keys in one query. Preserve ordering and any explicit behavior for missing rows.
