---
id: drizzle-query-in-loop
title: drizzle-query-in-loop
description: "A Drizzle statement executes once per loop iteration."
checker: performance
group: "ORM and query integrity checks"
impact: high
fixable: inline
related: [orm-query-in-loop, typeorm-transaction-in-loop, orm-count-materialization, typeorm-existence-materialization, typeorm-wide-projection]
---

## What it flags

A Drizzle query that runs once for every loop item. Building a query without running it is not reported.

A raw read that a Drizzle database's `execute()` runs once per loop iteration is reported too, when its argument is a Drizzle `sql` template that starts with `SELECT` and contains no `;`. With `drizzle-orm/pg-core`, the result must be awaited or otherwise consumed. A loop that is sequential by design is skipped. So is a template that passes the whole loop collection to `IN (...)` or `= ANY(...)`. Batch independent reads, and keep the original ordering and missing-row behavior.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "drizzle-query-in-loop": "off" }
}
```
