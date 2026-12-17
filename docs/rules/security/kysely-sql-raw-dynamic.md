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
- `sql.lit` receives a request value. It writes the value into the SQL text as a literal instead of binding it, so request data can change the statement.
- `sql.ref`, `sql.id` or `sql.table` receives a request value. These helpers quote the name but do not restrict it, so a caller can pick any column or table.

`sql.lit`, `sql.ref`, `sql.id` and `sql.table` are reported only for request data, since they usually take fixed names or constants.

The `sql` template tag binds its values and is never flagged.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "kysely-sql-raw-dynamic": "off" }
}
```
