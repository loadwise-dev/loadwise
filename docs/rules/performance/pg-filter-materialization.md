---
id: pg-filter-materialization
title: pg-filter-materialization
description: "A pg query loads an unbounded result that JavaScript then filters by equality."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
related: [prisma-filter-materialization]
---

## What it flags

Applying a literal equality filter in JS after loading an unbounded result.

Covers node-postgres `query()` results and postgres.js tagged queries (``(await sql`...`).filter(...)``) whose SQL text is literal apart from interpolated values. This includes a scalar array bound by `= ANY(...)`. Queries built with fragments, opaque arrays, or helpers such as `sql(table)` stay quiet.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check database collation and null semantics before moving the predicate.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-filter-materialization": "off" }
}
```
