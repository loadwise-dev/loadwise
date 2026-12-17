---
id: db-pool-client-not-released
title: db-pool-client-not-released
description: "A locally held database connection, transaction or session can leave its scope without being released."
checker: reliability
group: "Source rules"
impact: high
fixable: none
---

## What it flags

A local checkout that can leave its scope without returning its connection:

- `pg.Pool.connect()` and the mysql2 promise API's `pool.getConnection()`, released with `release()`;
- a mysql2 or mysql `pool.getConnection((error, connection) => ...)` callback that never releases the connection or passes it on;
- postgres.js `await sql.reserve()`, released with `release()` or declared with `using`;
- unmanaged transactions from Knex `await knex.transaction()`, Sequelize `await sequelize.transaction()` and Kysely `await db.startTransaction().execute()`, ended with `commit()` or `rollback()`;
- MongoDB and Mongoose `startSession()`, ended with `endSession()`.

A resource passed in recognized database query options (`{ transaction: t }`, `{ session }`, `.transacting(trx)`, `.session(session)`) or queried through (`trx('orders')`, a tagged `reserved` template) is still owned by the function. Passing it to another function, returning it or storing it hands ownership on, so nothing is reported. Managed Knex and Sequelize callbacks end their own transactions. A MongoDB `session.withTransaction()` callback completes the transaction. Its caller still owns and must end the session. TypeORM query runners have their own rule, `query-runner-not-released`; Prisma and Drizzle expose no manual checkout. A checkout released only in a `catch` block gets its own message, because the success path never releases it.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Keep work that uses the connection inside a `try` block and release it in `finally`. Commit a transaction on success and roll it back in a `catch` or `finally` block. If a separate owner needs the connection, make the ownership transfer explicit and ensure that owner releases it. A pool query manages its own checkout.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "db-pool-client-not-released": "off" }
}
```
