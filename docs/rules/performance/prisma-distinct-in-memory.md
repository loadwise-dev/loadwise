---
id: prisma-distinct-in-memory
title: prisma-distinct-in-memory
description: "Prisma findMany with distinct reads every matching row and de-duplicates in memory."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: inline
---

## What it flags

`findMany({ distinct })` reads every matching row and de-duplicates in Prisma's query engine, not with SQL `DISTINCT`.

This rule is hidden by default except when Loadwise confirms the following behavior. The query requests a page or selects a single non-unique field across the table. Prisma fetches every matching row before removing duplicates. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `groupBy` or a raw `SELECT DISTINCT` when the result contains exactly the distinct fields. Preserve the filters and check how the database compares and orders values, including nulls.

If you also select other fields, decide which row to keep for each key. For example, `distinct: ['storeId']` returns one product per store. `SELECT DISTINCT storeId, id` can return every product because each product has a different ID. To keep the newest product, rank rows within each store by creation time descending with a stable tie-breaker such as ID. Keep the first row per store, then apply the requested result order and pagination.

The rule stays quiet when the schema enables the `nativeDistinct` preview feature.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-distinct-in-memory": "off" }
}
```
