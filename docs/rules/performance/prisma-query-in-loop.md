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

This rule is shown by default for two confirmed patterns. Each matching iteration awaits a Prisma read keyed by the current row from a database query before the loop can advance. An awaited Promise.all maps a tRPC input array declared without an item limit. Its callback awaits create and references the returned ID in the createMany row mapper. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Consider a parameterized set query, relation load or bulk write if ordering and transaction behavior permit it. Prisma can already batch compatible `findUnique` calls.

A write can depend on an earlier awaited result or supply a row for a later operation on the same item. Review those dependencies and the ordering of side effects before changing the loop.

The development build can flag the parent `create` by default when a tRPC resolver directly awaits `Promise.all(orders.map(...))`. The Zod schema must declare an array of objects without an item limit. In the recognized callback, each item supplies data for an awaited `create`. The callback then maps the item’s child array into an awaited `createMany` on the same imported Prisma client, using the returned parent ID in each row.

Loadwise checks the input schema and how the array is used. A prior length guard, a mutation or an unresolved parent selection can prevent confirmation. Returning `Promise.all` without awaiting it does not qualify for this default finding. A contextual finding can still carry `confidence: "confirmed"`.

Check typical batch sizes before limiting concurrent callbacks. Preserve each parent ID, the order of dependent writes and per-item error handling.

Loadwise traces the collection the loop walks. A small fixed set, such as an array literal, an enum or a list that every caller of a non-exported function fills with a literal, makes the finding contextual.

Reads and key-only deletes over database rows or request input can carry `confidence: "confirmed"`. A key-only delete matches one field by a plain value, such as `where: { id: user.id }`. Filters using `contains` or several fields do not qualify for the delete check. The serial read and dependent write patterns above can appear by default. Use `--all-findings` to review contextual cases.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-query-in-loop": "off" }
}
```
