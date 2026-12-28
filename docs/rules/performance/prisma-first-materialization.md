---
id: prisma-first-materialization
title: prisma-first-materialization
description: "A Prisma query loads an unbounded result to read only its first row."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [pg-first-materialization]
---

## What it flags

Reading only index zero from an unbounded result.

With [Prisma 8 SQL](/guides/prisma-typeorm-drizzle#prisma-8), both `(await db.orm.public.Post.all())[0]` and `await db.orm.public.Post.all().first()` can load the full result. Calling `.first()` on the lazy rows adds no SQL limit. Check whether you can use `await db.orm.public.Post.first()` to request one row.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Preserve ordering and empty-result behavior when limiting the query.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-first-materialization": "off" }
}
```
