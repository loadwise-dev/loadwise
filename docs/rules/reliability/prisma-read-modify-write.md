---
id: prisma-read-modify-write
title: prisma-read-modify-write
description: "A Prisma read feeds a numeric update of the same row, losing concurrent updates."
checker: reliability
group: "Source rules"
impact: critical
fixable: inline
---

## What it flags

A direct read of one row feeds a numeric update of the same field and key.

In [Prisma 8 SQL](/guides/prisma-typeorm-drizzle#prisma-8), a read such as `const post = await posts.first({ id })` followed by `await posts.where({ id }).updateFirst({ views: post.views + 1 })` can overwrite a concurrent increment. The rule skips reads that use `.forUpdate()` or `.forNoKeyUpdate()`. Check that the read and write use the same transaction.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Review atomic arithmetic, an optimistic version check or serializable execution with retries.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-read-modify-write": "off" }
}
```
