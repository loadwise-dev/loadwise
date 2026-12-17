---
id: knex-raw-dynamic-text
title: knex-raw-dynamic-text
description: "A dynamic SQL fragment reaches Knex without parameter binding."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

A Knex `*Raw` fragment or `knex.raw` receives text built from a runtime value instead of `?`/`??` bindings.

The raw methods checked are `whereRaw`, `andWhereRaw`, `orWhereRaw`, `havingRaw`, `orHavingRaw`, `orderByRaw`, `groupByRaw`, `joinRaw` and `fromRaw`. Objection runs on Knex, so the same methods on its query builders, the `raw(text)` export of `objection` and `Model.raw(text)` are covered too.

A dependency member with a direct TypeScript annotation using an imported `Knex` type can identify the client even when its package types are unavailable.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "knex-raw-dynamic-text": "off" }
}
```
