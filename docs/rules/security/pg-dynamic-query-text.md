---
id: pg-dynamic-query-text
title: pg-dynamic-query-text
description: "Dynamic SQL text reaches the PostgreSQL client without parameter binding."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

Runtime fragments enter SQL text directly.

- node-postgres (`pg`): a `query` call on a `Pool` or `Client` whose text is a template or concatenation with a runtime part.
- postgres.js (`postgres`): `sql.unsafe(text)` on a client from `postgres(...)` or typed from the package. A request value in the text makes the finding default; assembled text with no traced part is contextual. The `sql` tagged template binds its values and is never flagged.

Other PostgreSQL clients are covered by their own rules: Prisma, TypeORM, Sequelize, Knex, Drizzle, Kysely and MikroORM.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Bind data as parameters and verify how any dynamic identifiers are chosen and quoted. A finding is a code-review prompt.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-dynamic-query-text": "off" }
}
```
