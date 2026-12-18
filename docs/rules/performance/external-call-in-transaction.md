---
id: external-call-in-transaction
title: external-call-in-transaction
description: "An external call is awaited inside a database transaction, holding its connection and locks."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

An external call is awaited inside a database transaction callback, holding the connection and locks until it returns. A call joined into a `Promise.all` or `Promise.allSettled` that the transaction callback awaits or returns counts too. The rule also follows direct returns and promises stored in a const and awaited later.

The transaction can be a callback, inline or passed by name from a function declaration or a `const` initializer (`$transaction`, TypeORM, Sequelize, Knex, Objection and Drizzle `transaction`, Kysely `transaction().execute`, postgres.js `sql.begin`, Mongoose `connection.transaction`, `withTransaction`, MikroORM `transactional`) or the range between an unmanaged start and its commit in one function: a TypeORM QueryRunner, pg `BEGIN` and `COMMIT`, mysql2 `beginTransaction()` and `commit()` or `rollback()`, or a Knex or Sequelize transaction object committed or rolled back. In pg, `ROLLBACK` ends the range. `ROLLBACK TO SAVEPOINT` keeps it open, including when comments separate the keywords. In an unmanaged range, code after an earlier commit or rollback on another branch is not counted as inside the transaction; after an unbraced `if (...) await trx.commit();` the main path still is. Code in a `catch` or `finally` block counts only before a commit or rollback in that same block. Inside a callback, a function the callback returns, directly or through a local it returns, is not counted either.

A named local helper needs a reference outside its own body to supply a transaction context for the callback it passes.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Move it before the transaction or after commit; side effects cannot roll back.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "external-call-in-transaction": "off" }
}
```
