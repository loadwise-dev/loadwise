---
id: sequelize-dynamic-query-text
title: sequelize-dynamic-query-text
description: "Dynamic SQL text reaches Sequelize without parameter binding."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

`sequelize.query` or `literal` receives SQL text built from a runtime value instead of `replacements` or `bind`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sequelize-dynamic-query-text": "off" }
}
```
