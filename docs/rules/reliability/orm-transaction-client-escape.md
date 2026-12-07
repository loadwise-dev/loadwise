---
id: orm-transaction-client-escape
title: orm-transaction-client-escape
description: "A write inside a database transaction runs on the outer handle instead of the transaction."
checker: reliability
group: "Source rules"
impact: critical
fixable: manual
related: [prisma-transaction-client-escape, typeorm-transaction-client-escape]
---

## What it flags

An awaited write inside a transaction that goes through the outer database handle instead of the transaction, so it runs on another pooled connection or session. It is not rolled back when the transaction fails, it can wait on rows the transaction has locked, and each request holds two connections.

- Knex: `knex(table).insert/update/del/...` inside `knex.transaction(async trx => ...)` or between `trx = await knex.transaction(...)` and `trx.commit()`, on the same `knex` handle and without `.transacting(...)`.
- Objection: `Model.query().insert/patch/update/delete/...` without a transaction argument inside `Model.transaction(...)`, `transaction(knex, ...)` or a Knex transaction.
- Drizzle: `db.insert/update/delete(...)` inside `db.transaction(async tx => ...)`.
- Kysely: `db.insertInto/updateTable/deleteFrom/replaceInto/mergeInto(...)` inside `db.transaction().execute(async trx => ...)`.
- postgres.js: a literal `insert`, `update`, `delete` or `merge` tagged template on the outer `sql` inside `sql.begin(...)`.
- Sequelize: a model `create`, `bulkCreate`, `update`, `destroy`, `upsert`, `increment`, `decrement`, `restore` or `findOrCreate` without a `transaction` option inside `sequelize.transaction(...)` or between `t = await sequelize.transaction()` and `t.commit()`.
- Mongoose and the MongoDB driver: a model or collection write (`create`, `insertOne`, `insertMany`, `updateOne`, `updateMany`, `replaceOne`, `deleteOne`, `deleteMany`, `findOneAnd*`, `findByIdAnd*`, `bulkWrite`) without a `session` option or `.session(...)` inside `connection.transaction(...)` or `session.withTransaction(...)`.
- pg: a literal write statement through a pool between `client.query('BEGIN')` and `client.query('COMMIT')`.
- mysql2: a literal write statement through a pool between `conn.beginTransaction()` and `conn.commit()`.

Each library needs evidence from its types: the transaction and the write must both be declared by the same library family. A write through another library, another instance of the same builder, a receiver local to the function, or options built elsewhere (a variable or a spread) is left alone. Sequelize findings are dropped when the project calls `Sequelize.useCLS(...)`, and Mongoose model findings when it sets `transactionAsyncLocalStorage`, since both route queries to the transaction without an argument (MongoDB driver writes still need the session). Writes reached only through a helper function are not followed.

Prisma and TypeORM have their own rules, [`prisma-transaction-client-escape`](prisma-transaction-client-escape.md) and [`typeorm-transaction-client-escape`](typeorm-transaction-client-escape.md). Not covered: MikroORM, whose `em.transactional()` routes the global `em` to the transaction through its context; better-sqlite3, which has one connection and a synchronous `db.transaction(fn)`; and Mongoose `doc.save()`, since a document loaded with a session saves with it.

## How to review or fix

Run the write through the transaction: `trx(table)` or `.transacting(trx)` in Knex, `Model.query(trx)` in Objection, the callback's `tx` or `trx` in Drizzle, Kysely and postgres.js, `{ transaction: t }` in Sequelize, `{ session }` in Mongoose and the MongoDB driver, and the client or connection that began the transaction in pg and mysql2. If the write must survive a rollback (an audit row, for example), move it after the transaction commits.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-transaction-client-escape": "off" }
}
```
