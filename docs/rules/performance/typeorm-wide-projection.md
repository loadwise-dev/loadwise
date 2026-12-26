---
id: typeorm-wide-projection
title: typeorm-wide-projection
description: "A TypeORM DTO projection loads wide columns it never uses."
checker: performance
group: "ORM and query integrity checks"
impact: low
fixable: inline
related: [drizzle-query-in-loop, orm-query-in-loop, typeorm-transaction-in-loop, orm-count-materialization, typeorm-existence-materialization]
---

## What it flags

A TypeORM read loads large columns that the code never uses when it maps the rows to a DTO. Add `select` with only the fields used, after checking that no subscriber needs the full entity.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "typeorm-wide-projection": "off" }
}
```
