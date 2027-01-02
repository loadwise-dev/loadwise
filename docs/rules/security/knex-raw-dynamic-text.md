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

This rule is hidden by default except when Loadwise confirms the following behavior. A request value is written into the SQL text unconverted and unchecked, so the client can change the statement. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "knex-raw-dynamic-text": "off" }
}
```
