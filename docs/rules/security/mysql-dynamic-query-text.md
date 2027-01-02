---
id: mysql-dynamic-query-text
title: mysql-dynamic-query-text
description: "Dynamic SQL text reaches a MySQL client without parameter binding."
checker: security
group: "Rules"
impact: critical
fixable: inline
---

## What it flags

A `mysql`/`mysql2` `query` or `execute` receives SQL text built from a runtime value instead of `?` placeholders.

This rule is hidden by default except when Loadwise confirms the following behavior. A request value is written into the SQL text unconverted and unchecked, so the client can change the statement. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mysql-dynamic-query-text": "off" }
}
```
