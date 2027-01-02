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

This rule is hidden by default except when Loadwise confirms the following behavior. A request value is written into the SQL text unconverted and unchecked, so the client can change the statement. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sequelize-dynamic-query-text": "off" }
}
```
