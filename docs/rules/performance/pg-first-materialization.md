---
id: pg-first-materialization
title: pg-first-materialization
description: "A pg query loads an unbounded result to read only its first row."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [prisma-first-materialization]
---

## What it flags

Reading only index zero from an unbounded result.

Covers node-postgres `query()` results and postgres.js tagged queries (``(await sql`...`)[0]``, or `` const [row] = await sql`...` `` with an ORDER BY) whose SQL text is literal apart from interpolated values. This includes a scalar array bound by `= ANY(...)`. An `id =` comparison does not bound a postgres.js read when a simple alternate `OR` branch can match other rows. The entire parameterized filter may be wrapped in one pair of parentheses. Queries built with fragments, opaque arrays, or helpers such as `sql(table)` stay quiet.

## How to review or fix

Preserve ordering and empty-result behavior when limiting the query.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-first-materialization": "off" }
}
```
