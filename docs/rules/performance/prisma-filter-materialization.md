---
id: prisma-filter-materialization
title: prisma-filter-materialization
description: "A Prisma query loads an unbounded result that JavaScript then filters by equality."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [pg-filter-materialization]
---

## What it flags

Applying a literal equality filter in JS after loading an unbounded result.

In [Prisma 8 SQL](/guides/prisma-typeorm-drizzle#prisma-8), `(await db.orm.public.Post.all()).filter(row => row.id === 1)` transfers the full collection. Consider `await db.orm.public.Post.where({ id: 1 }).all()` if the comparisons are equivalent.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The suggested edit requires review. Check database collation and null handling before moving the predicate. For example, a case-insensitive database comparison may match both `"Open"` and `"open"` where JavaScript matched only one.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-filter-materialization": "off" }
}
```
