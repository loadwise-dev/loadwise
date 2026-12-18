---
id: drizzle-last-insert-id
title: drizzle-last-insert-id
description: "A MySQL insert is followed by an extra query for its generated ID."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: inline
---

## What it flags

A Drizzle MySQL insert is followed by a separate query for the last generated ID. The same lookup on a mysql2 pool, Knex or Kysely is covered by [`mysql-last-insert-id-on-pool`](../reliability/mysql-last-insert-id-on-pool.md).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Review using the insert result directly, especially when the database handle uses a connection pool.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "drizzle-last-insert-id": "off" }
}
```
