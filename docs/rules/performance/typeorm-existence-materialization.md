---
id: typeorm-existence-materialization
title: typeorm-existence-materialization
description: "A TypeORM entity is loaded only to check whether it exists."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: inline
related: [drizzle-query-in-loop, orm-query-in-loop, typeorm-transaction-in-loop, orm-count-materialization, typeorm-wide-projection]
---

## What it flags

A `findOne` or `findOneBy` result is used only as yes or no, as in `if (await repo.findOneBy({ id }))`. Use `exists()` or `existsBy()` with the same filter. Entity-load hooks and subscribers will not run.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "typeorm-existence-materialization": "off" }
}
```
