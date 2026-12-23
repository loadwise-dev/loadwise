---
id: prisma-count-materialization
title: prisma-count-materialization
description: "A Prisma query loads rows only to count them."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [pg-count-materialization]
---

## What it flags

Counting an immediately loaded result.

In [Prisma 8 SQL](/guides/prisma-typeorm-drizzle#prisma-8), `(await db.orm.public.Post.where({ status: 'draft' }).all()).length` transfers every matching row. If you only need the number, review whether the collection's `.aggregate(...)` can count the same rows. A query with an explicit row limit can be counting just one page.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use a database count with equivalent predicates and handle its return type.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-count-materialization": "off" }
}
```
