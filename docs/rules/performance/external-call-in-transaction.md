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

An external call is awaited inside a database transaction callback, holding the connection and locks until it returns.

The transaction can be a callback (`$transaction`, TypeORM, Sequelize, Knex, Objection and Drizzle `transaction`, Kysely `transaction().execute`, postgres.js `sql.begin`, Mongoose `connection.transaction`, `withTransaction`, MikroORM `transactional`) or the range between an unmanaged start and its commit in one function: a TypeORM QueryRunner, pg `BEGIN` and `COMMIT`, mysql2 `beginTransaction()` and `commit()` or `rollback()`, or a Knex or Sequelize transaction object committed or rolled back. In an unmanaged range, code in a `catch` or `finally` block or after an earlier commit or rollback on another branch is not counted as inside the transaction. Inside a callback, a function the callback returns is not counted either.

## How to review or fix

Move it before the transaction or after commit; side effects cannot roll back.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "external-call-in-transaction": "off" }
}
```
