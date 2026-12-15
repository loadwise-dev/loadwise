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

## How to review or fix

Use `Count()` or `CountAsync()` directly on the query so the database can return a count without transferring the rows.
