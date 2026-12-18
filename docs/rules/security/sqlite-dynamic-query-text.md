---
id: sqlite-dynamic-query-text
title: sqlite-dynamic-query-text
description: "Dynamic SQL text reaches a SQLite client without parameter binding."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

SQL text built from a runtime value reaches a SQLite database handle instead of `?` or named parameters:

- better-sqlite3 and `node:sqlite`: `db.prepare(text)` and `db.exec(text)`;
- `sqlite3` and the `sqlite` wrapper: `db.run`, `db.get`, `db.all`, `db.each`, `db.exec` and `db.prepare`.

The handle must come from one of these packages, by its declared `Database` or `DatabaseSync` type, or by the `new Database(...)`, `new DatabaseSync(...)` or `open(...)` call that created it. A statement's `run`, `get` and `all` take bound values, so they are not sinks. A request value in the text makes the finding default, unless it is checked against an allowlist or a closed pattern first; assembled text with no traced part is contextual.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sqlite-dynamic-query-text": "off" }
}
```
