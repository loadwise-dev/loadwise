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

Covers node-postgres `query()` results and postgres.js tagged queries (``(await sql`...`)[0]``, or `` const [row] = await sql`...` `` when the query has an ORDER BY and no `id` equality) whose SQL text is literal apart from interpolated values; a query built with fragments or helpers such as `sql(table)` is left alone.

## How to review or fix

Preserve ordering and empty-result behavior when limiting the query.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-first-materialization": "off" }
}
```
