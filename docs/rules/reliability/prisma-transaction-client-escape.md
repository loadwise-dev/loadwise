---
id: prisma-transaction-client-escape
title: prisma-transaction-client-escape
description: "A Prisma call inside an interactive transaction uses the outer client instead of the transaction client."
checker: reliability
group: "Source rules"
impact: critical
fixable: inline
---

## What it flags

A direct model operation uses the same outer client that opened an interactive transaction.

With [Prisma 8 SQL](/guides/prisma-typeorm-drizzle#prisma-8), a write through `db.orm.public.Post` inside `db.transaction(async tx => ...)` can escape the transaction. The rule also checks nested transactions and a directly awaited or returned helper in the same file that writes through the outer client. If the write must roll back with the transaction, use the callback's `tx.orm.public.Post` and pass that client to the helper.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Verify that the operation belongs inside that transaction.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-transaction-client-escape": "off" }
}
```
