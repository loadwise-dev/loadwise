---
id: typeorm-dynamic-query-text
title: typeorm-dynamic-query-text
description: "A dynamic SQL fragment reaches TypeORM without parameter binding."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

A TypeORM `query` or a query-builder condition, order, group, select or join receives SQL text built from a runtime value.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "typeorm-dynamic-query-text": "off" }
}
```
