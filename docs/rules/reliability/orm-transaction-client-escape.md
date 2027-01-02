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

A write inside a transaction that goes through the outer database handle instead of the transaction, so it runs on another pooled connection or session. It is not rolled back when the transaction fails, it can wait on rows the transaction has locked, and each request holds two connections.

- Knex: `knex(table).insert/update/del/...` inside `knex.transaction(async trx => ...)` or between `trx = await knex.transaction(...)` and `trx.commit()`, on the same `knex` handle and without `.transacting(...)`.
- Objection: `Model.query().insert/patch/update/delete/...` without a transaction argument inside `Model.transaction(...)`, `transaction(knex, ...)` or a Knex transaction.
- Drizzle: `db.insert/update/delete(...)` inside `db.transaction(async tx => ...)`.
- Kysely: `db.insertInto/updateTable/deleteFrom/replaceInto/mergeInto(...)` inside `db.transaction().execute(async trx => ...)`.
- postgres.js: a literal write tagged template on the outer `sql` inside `sql.begin(...)`.
- Sequelize: a model `create`, `bulkCreate`, `update`, `destroy`, `upsert`, `increment`, `decrement`, `restore` or `findOrCreate` without a `transaction` option inside `sequelize.transaction(...)` or between `t = await sequelize.transaction()` and `t.commit()`.
- Mongoose and the MongoDB driver: a model or collection write (`create`, `insertOne`, `insertMany`, `updateOne`, `updateMany`, `replaceOne`, `deleteOne`, `deleteMany`, `findOneAnd*`, `findByIdAnd*`, `bulkWrite`) without a `session` option or `.session(...)` inside `connection.transaction(...)` or `session.withTransaction(...)`.
- pg: a literal write statement through a pool between `client.query('BEGIN')` and `client.query('COMMIT')` or `ROLLBACK` (`ROLLBACK TO SAVEPOINT` keeps the transaction open).
- mysql2: a literal write statement through a pool between `conn.beginTransaction()` and `conn.commit()` or `conn.rollback()`.

A write statement is `INSERT`, `UPDATE`, `DELETE`, `MERGE` or MySQL `REPLACE`, after leading SQL comments, including MySQL `#` comments, or a `WITH` query whose statement or CTE modifies data. Comments and quoted tokens within a CTE do not count as writes. The write counts when the transaction waits for it, including when it awaits or returns a `Promise.all` or `Promise.allSettled` containing the write (directly or through `items.map(...)`). Built-in `globalThis.Promise` calls also count, including when the transaction awaits or returns their `.then`, `.catch` or `.finally` chain. The rule also follows direct returns and promises stored in a const and awaited later. The callback can be inline, a function declaration, or a function stored in a `const` and passed by name (`knex.transaction(work)`). Inside a nested transaction or savepoint, a write on the handle of any enclosing transaction counts. An unmanaged transaction can also be assigned to a declared variable (`trx = await knex.transaction()`).

Each library needs evidence from its types: the transaction and the write must both be declared by the same library family. A write through another library, another instance of the same builder, a receiver local to the function, or options built elsewhere (a variable, a spread or a key computed from a value) is left alone. The final `transaction` or `session` option is read under a plain, quoted or `['computed']` key; set to the built-in `undefined` or to `null`, or passed that way to `.transacting(...)` or `.session(...)`, it binds nothing and the write is reported. An empty value also cannot supply a binding under a computed key. The rule generally treats references to a transaction client in a write as evidence of binding. A shadowing local with the same name has its own binding.

For Sequelize, storing a string-valued `client.id` directly in row data passed to `create`, `update` or `upsert` does not bind the write. For example, `Audit.create({ transactionId: client.id })` records the ID but still needs `{ transaction: client }` as its second argument unless automatic routing is enabled. When a direct module startup statement calls the package-owned `Sequelize.useCLS(...)`, the rule allows omitted or undefined transaction options. An explicit `{ transaction: null }` in the write options opts out of that routing and can still be reported.

Mongoose model findings are dropped when package-resolved startup settings establish that `transactionAsyncLocalStorage` is enabled, either by name or through an inline options object. The rule accounts for later settings in the same file and keeps reporting when conditional overrides or conflicting files leave the value uncertain. MongoDB driver writes still need the session. Mentions in comments or strings do not count. Writes reached only through a helper function are not followed, and in an unmanaged transaction a write in a `catch` or `finally` block before a rollback is left alone because it is often meant to outlive the rollback. A write before a commit in the handler can still be reported.

Prisma and TypeORM have their own rules, [`prisma-transaction-client-escape`](prisma-transaction-client-escape.md) and [`typeorm-transaction-client-escape`](typeorm-transaction-client-escape.md). Not covered: MikroORM, whose `em.transactional()` routes the global `em` to the transaction through its context; better-sqlite3, which has one connection and a synchronous `db.transaction(fn)`; and Mongoose `doc.save()`, since a document loaded with a session saves with it.

A named local helper needs a reference outside its own body to supply a transaction context for the callback it passes.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Run the write through the transaction: `trx(table)` or `.transacting(trx)` in Knex, `Model.query(trx)` in Objection, the callback's `tx` or `trx` in Drizzle, Kysely and postgres.js, `{ transaction: t }` in Sequelize, `{ session }` in Mongoose and the MongoDB driver, and the client or connection that began the transaction in pg and mysql2. If the write must survive a rollback (an audit row, for example), move it after the transaction commits.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-transaction-client-escape": "off" }
}
```
