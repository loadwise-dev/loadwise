---
id: kysely-sql-raw-dynamic
title: kysely-sql-raw-dynamic
description: "A dynamic value reaches a Kysely `sql` helper that does not bind it."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

- `sql.raw(text)` or `CompiledQuery.raw(text)` from `kysely` receives text built from a runtime value. A request value makes the finding default; assembled text with no traced part is contextual.
- `sql.lit`, `sql.ref`, `sql.id` or `sql.table` receives a request value. These helpers quote their argument, so only request data is reported: it still lets a caller pick any column or table.

The `sql` template tag binds its values and is never flagged.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "kysely-sql-raw-dynamic": "off" }
}
```
