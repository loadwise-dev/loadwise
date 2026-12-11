---
id: prisma-query-in-loop
title: prisma-query-in-loop
description: "A Prisma query runs once per loop iteration."
checker: performance
group: "Source checks"
impact: high
fixable: inline
related: [pg-query-in-loop]
---

## What it flags

Per-item queries.

## How to review or fix

Consider a parameterized set query, relation load or bulk write if ordering and transaction behavior permit it. Prisma can already batch compatible `findUnique` calls.

Contextual findings flag writes that consume an earlier awaited result or whose returned row feeds a later awaited operation for the same item. Review those dependencies and the ordering of side effects before changing the loop.

When a tRPC procedure validates an input with an unbounded Zod array schema, the rule can report a dependent Prisma write for each item as a default finding. It leaves the write sequence for manual review.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-query-in-loop": "off" }
}
```
