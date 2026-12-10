---
id: pg-top-k-materialization
title: pg-top-k-materialization
description: "A pg query loads an unbounded result that JavaScript sorts to keep the top rows."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
related: [prisma-top-k-materialization]
---

## What it flags

Sorting an unbounded result with a numeric comparator to keep the top rows.

Covers node-postgres `query()` results and postgres.js tagged queries (``(await sql`...`).sort(...).slice(0, k)``) whose SQL text is literal apart from interpolated values. This includes a scalar array bound by `= ANY(...)`. Queries built with fragments, opaque arrays, or helpers such as `sql(table)` stay quiet.

## How to review or fix

Use database ordering and a limit with a stable tie-breaker.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-top-k-materialization": "off" }
}
```
