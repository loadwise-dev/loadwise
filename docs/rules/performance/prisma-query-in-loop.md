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

A Prisma query runs once for every loop item.

With [Prisma 8 SQL](/guides/prisma-typeorm-drizzle#prisma-8), a loop can issue a query through `.first({ id })`, a write such as `.updateFirst(...)`, or a consumed `.all()` result. For example, `Promise.all(ids.map(id => db.orm.public.Post.where({ authorId: id }).all()))` runs a query per ID. Building a plan with `.build()` alone is quiet. Running it with `db.query(plan)` in the loop can trigger this rule. Review batching manually for Prisma 8.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Consider a parameterized set query, relation load or bulk write if ordering and transaction behavior permit it. Prisma can already batch compatible `findUnique` calls.

Contextual findings flag writes that consume an earlier awaited result or whose returned row feeds a later awaited operation for the same item. Review those dependencies and the ordering of side effects before changing the loop.

When a tRPC procedure validates an input with an unbounded Zod array schema, the rule can report a dependent Prisma write for each item as a default finding. It leaves the write sequence for manual review.

Loadwise traces the collection the loop walks. A small fixed set, such as an array literal, an enum or a list that every caller of a non-exported function fills with a literal, makes the finding contextual. When a read or a key-only delete runs in a loop over database query rows or request input, the finding carries `confidence: "confirmed"` and names the traced source. A key-only delete matches a single field by a plain value, such as `where: { id: user.id }`; a filter such as `contains` or one over several fields is not confirmed. Writes are not confirmed this way because each item often carries its own payload. Confirmation sets review priority, not visibility: while the rule is hidden by default, a confirmed finding stays hidden too and is listed first once you include the rule's findings. A loop over any other or untraced collection keeps its usual tier.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-query-in-loop": "off" }
}
```
