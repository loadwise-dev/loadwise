---
id: typeorm-unused-count
title: typeorm-unused-count
description: "A TypeORM count-and-list query discards its total in immediate tuple destructuring."
checker: performance
group: "Async work and sorting"
impact: medium
fixable: inline
---

## What it flags

A typed TypeORM `findAndCount()`, `findAndCountBy()` or `getManyAndCount()` call returns rows and a count but the awaited destructuring only keeps the rows.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `find()`, `findBy()` or `getMany()` with the same filters and paging when the count is unnecessary.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "typeorm-unused-count": "off" }
}
```
