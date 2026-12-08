---
id: mikro-orm-dynamic-query-text
title: mikro-orm-dynamic-query-text
description: "Dynamic SQL text reaches MikroORM without parameter binding."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

SQL text built from a runtime value reaches a MikroORM raw-SQL API from an `@mikro-orm/*` package:

- `em.execute(text)` and `em.getConnection().execute(text)`;
- `raw(text)` and `sql.raw(text)`;
- a text condition in a query builder's `where`, `andWhere`, `orWhere`, `having`, `andHaving` or `orHaving`.

Text with `?` placeholders and a params array, the `sql` template tag, and object conditions bind their values and stay quiet. A query builder's `orderBy` takes an object map, so it is not a text sink. A request value in the text makes the finding default; assembled text with no traced part is contextual.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mikro-orm-dynamic-query-text": "off" }
}
```
