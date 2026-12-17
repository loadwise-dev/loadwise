---
id: prisma-relation-count-in-list
title: prisma-relation-count-in-list
description: "A paged Prisma findMany selects a relation _count computed over the whole related table."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: inline
---

## What it flags

A paged `findMany` selects `_count` of a relation, which Prisma computes over the whole related table.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Fetch the page, then `groupBy` for the page ids and merge the counts.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-relation-count-in-list": "off" }
}
```
