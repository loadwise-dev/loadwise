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

This rule is hidden by default except when Loadwise confirms the following behavior. The query asks for a page with take, but Prisma removes duplicates after reading the rows, so take does not bound what the database returns. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `groupBy` or a raw `SELECT DISTINCT`. Quiet when the `nativeDistinct` preview feature is enabled.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-distinct-in-memory": "off" }
}
```
