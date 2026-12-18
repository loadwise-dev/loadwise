---
id: typeorm-load-then-save
title: typeorm-load-then-save
description: "A TypeORM entity is loaded only to change a few fields and save it back."
checker: performance
group: "ORM and query integrity checks"
impact: high
fixable: inline
---

## What it flags

A repository entity is loaded only to change a few fields and then `save()`d, costing a SELECT, an UPDATE and a transaction. Sequelize and Mongoose records saved with `x.save()` are covered by [`orm-load-then-save`](orm-load-then-save.md).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `update()` or `increment()`; entity listeners and subscribers for update will not run.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "typeorm-load-then-save": "off" }
}
```
