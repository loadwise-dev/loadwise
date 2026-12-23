---
id: repeated-db-span
title: repeated-db-span
description: "A trace shows many similar sibling database calls under one parent."
checker: performance
group: "Trace checks in other languages and databases"
impact: high
fixable: manual
---

## What it flags

Five similar sibling DB calls by default, grouped by resource, trace, parent and recorded database target. SQL statements, query summaries, operation/collection pairs and recognized DynamoDB `GetItem` events can provide signatures. Namespace-only MongoDB or DynamoDB groups call for inspection of the actual predicates.

## Configuration

Use `loadwise perf traces <file> --threshold 5` to require five matching calls before reporting a group. The `rules` setting in `loadwise.config.json` does not apply to trace reports.
