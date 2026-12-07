---
id: check-then-update-race
title: check-then-update-race
description: "A numeric database field or Redis value is read, changed in JavaScript and written back without a transaction or lock, losing concurrent updates."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A numeric field of one record is read, changed in JavaScript and written back without a transaction or lock, losing concurrent updates. Each library is recognized from the package that declares the called method:

- **Mongoose and Sequelize:** `findById`, `findOne` or `findByPk`, then `doc.save()` after `doc.balance -= amount`, or `updateOne`/`update`/`findByIdAndUpdate`/`findOneAndUpdate` with `{ balance: doc.balance - amount }`.
- **TypeORM:** `findOne`, `findOneBy`, `findOneOrFail`, `findOneByOrFail`, or a query builder's `getOne`/`getOneOrFail`, then `repository.save(entity)` or `entity.save()` after a numeric edit, or `update`/`save`/query-builder `set` with a value computed from the entity. A `@VersionColumn` does not exempt it: TypeORM increments the column on save but never rejects a stale save.
- **MikroORM:** `em.findOne` or `findOneOrFail`, then a numeric edit and `em.flush()` or `em.persistAndFlush(entity)`, or `em.nativeUpdate` with a computed value.
- **Drizzle:** `const [row] = await db.select()...` or `db.query.*.findFirst`, then `db.update(table).set({ balance: row.balance - amount })`.
- **Knex and Objection:** `.first()` (Objection also `findById` and `findOne`), then `.update(...)`, `.patch(...)` or `patchAndFetchById`/`updateAndFetchById` with a computed value. A Knex row without types counts when the same column is written back and the other operand is a number.
- **Kysely:** `executeTakeFirst` or `executeTakeFirstOrThrow`, then `updateTable(...).set({ balance: row.balance - amount })`.
- **MongoDB driver:** `collection.findOne`, then `updateOne` or `findOneAndUpdate` with `{ $set: { balance: doc.balance - amount } }` (Mongoose `$set` updates count too).
- **Redis (ioredis and node-redis):** `const value = await redis.get(key)` then `redis.set(key, Number(value) + amount)`, and `hget` then `hset` on the same key and field. The value may be parsed with `Number`, `parseInt`, `parseFloat` or unary `+`.

Not flagged:

- a read that locks the row or runs on a transaction: a TypeORM `lock` option or `.setLock()`, `.forUpdate()`/`.forShare()` (Knex, Objection, Kysely), Drizzle `.for('update')`, a MikroORM `lockMode` option, a `session` or `transaction` option, Mongoose `.session()`, or Knex `.transacting(trx)`;
- a write inside a transaction callback (`transaction`, `transactional`, `withTransaction`, Kysely `transaction().execute`);
- a MikroORM entity with an optimistic version column (`@Version` or `@Property({ version: true })`), on the entity or a class it extends;
- a Redis write in a function that calls `WATCH`, a write to a different key, and a key built with a call (`nextKey()`), which may differ between the read and the write;
- a value derived from the read and written to another column (`{ previousBalance: row.balance - amount }`).

Findings outside a request handler are contextual, because concurrent writers may not exist there.

Libraries left out: node-postgres, postgres.js and mysql2 take SQL text, so the read and the write would have to be matched by parsing both statements; better-sqlite3 is synchronous, so a read and a write in one process cannot interleave; Prisma has its own rule, `prisma-read-modify-write`.

## How to fix it

Make the database do the arithmetic in one statement: `$inc`, Sequelize `increment`, TypeORM `increment`, `UPDATE accounts SET balance = balance - $1 WHERE id = $2 AND balance >= $1`, or Redis `INCRBY`/`INCRBYFLOAT`/`HINCRBY`. When the new value needs more logic than one statement can hold, read the row with a lock inside a transaction, or add a version column the write checks so a stale write fails.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "check-then-update-race": "off" }
}
```
