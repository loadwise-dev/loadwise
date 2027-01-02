---
id: prisma-raw-unsafe-dynamic
title: prisma-raw-unsafe-dynamic
description: "Dynamic SQL text reaches an unsafe Prisma raw-query method."
checker: security
group: "Rules"
impact: critical
fixable: inline
---

## What it flags

`$queryRawUnsafe`, `$executeRawUnsafe` or `Prisma.raw` receives SQL text built from a runtime value.

This rule is hidden by default except when Loadwise confirms the following behavior. A request value is written into the SQL text unconverted and unchecked, so the client can change the statement. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-raw-unsafe-dynamic": "off" }
}
```
