---
id: csharp-ef-from-sql-raw
title: csharp-ef-from-sql-raw
description: "FromSqlRaw or ExecuteSqlRaw receives a concatenated or interpolated string, risking SQL injection."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

`FromSqlRaw` or `ExecuteSqlRaw` receives concatenated SQL or SQL containing an interpolation expression. The check examines the SQL argument separately from any values passed as parameters.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `FromSqlInterpolated` or bind parameters.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "csharp-ef-from-sql-raw": "off" }
}
```
