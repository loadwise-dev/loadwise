---
id: check-then-update-race
title: check-then-update-race
description: "A numeric field or Redis value is read, changed in JavaScript and written back without a lock, losing concurrent updates."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A numeric field of one record is read, changed in JavaScript and written back without a transaction or lock, losing concurrent updates. Each library is recognized from the package that declares the called method:

- **Mongoose and Sequelize:** `findById`, `findOne` or `findByPk`, then `doc.save()` after `doc.balance -= amount`, or `updateOne`/`update`/`findByIdAndUpdate`/`findOneAndUpdate` with `{ balance: doc.balance - amount }`, including a Mongoose document's own `doc.updateOne({ balance: ... })`.
- **TypeORM:** `findOne`, `findOneBy`, `findOneOrFail`, `findOneByOrFail`, or a query builder's `getOne`/`getOneOrFail`, then `repository.save(entity)`, `repository.save([entity, ...])` or `entity.save()` after a numeric edit, or `update`/`save`/query-builder `set` with a value computed from the entity. A `@VersionColumn` does not exempt it: TypeORM increments the column on save but never rejects a stale save. An optimistic `lock: { mode: 'optimistic', version }` or `.setLock('optimistic', version)` only checks the version while reading, so it does not exempt it either.
- **MikroORM:** `em.findOne` or `findOneOrFail` (also through `orm.em` or `em.getRepository(Entity)`), then a numeric edit and `em.flush()` on the same manager or `em.persistAndFlush(entity)` (or an array of entities), or `em.nativeUpdate(Entity, where, data)` or `repository.nativeUpdate(where, data)` with a computed value.
- **Drizzle:** `const [row] = await db.select()...` or `db.query.*.findFirst`, then `db.update(table).set({ balance: row.balance - amount })`.
- **Knex and Objection:** `.first()` (Objection also `findById` and `findOne`), then `.update(...)`, `.patch(...)` or `patchAndFetchById`/`updateAndFetchById` with a computed value. A Knex row without types counts when the same column is written back and the other operand is a number.
- **Kysely:** `executeTakeFirst` or `executeTakeFirstOrThrow`, then `updateTable(...).set({ balance: row.balance - amount })`.
- **MongoDB driver:** `collection.findOne`, then `updateOne` or `findOneAndUpdate` with `{ $set: { balance: doc.balance - amount } }` (Mongoose `$set` updates count too).
- **Redis (ioredis and node-redis):** `const value = await redis.get(key)` then `redis.set(key, Number(value) + amount)`, and `hget` then `hset` on the same key and field, also when the write is queued with `multi()` or `pipeline()`, which do not re-check the value read before them. The value may be parsed with `Number`, `parseInt`, `parseFloat` or unary `+`.

A written value may be computed into a `const` first (`const balance = row.balance - amount`, then `{ balance }`).

Not flagged:

- a read that locks the row or runs on a transaction: a proven pessimistic TypeORM `lock` mode or `.setLock()`, `.forUpdate()`/`.forShare()` (Knex, Objection, Kysely), Drizzle `.for('update')`, a MikroORM `lockMode` option, a `transaction` option or Knex `.transacting(trx)`;
- a read and write within the same transaction callback (`transaction`, `transactional`, `withTransaction`, Kysely `transaction().execute`);
- a MikroORM entity with an optimistic version column (`@Version` or `@Property({ version: true })`), on the entity or a class it extends;
- a Redis write committed by `MULTI/EXEC` after an awaited `WATCH` on the same client and key before the read, unless a prior transaction or `UNWATCH` cleared it. A transaction held in a constant is followed to a later `EXEC` in the same block. A reassigned GET result, a write to a different key and a key built with a call (`nextKey()`) also stay quiet;
- a value derived from the read and written to another column (`{ previousBalance: row.balance - amount }`).

Findings outside a request handler are contextual, because concurrent writers may not exist there.

For options passed through a variable, the rule checks the object literal, direct assignments and conditional paths in the same block before the call, or a required guard property in the option type when the literal is unavailable. A guard that might be absent or cleared before the call does not protect the read.

A MongoDB or Mongoose session alone does not establish an active transaction. A transaction on the write alone does not retroactively protect the earlier read. The rule does not compare transaction objects passed through separate calls.

Libraries left out: node-postgres, postgres.js and mysql2 take SQL text, so the read and the write would have to be matched by parsing both statements; better-sqlite3 is synchronous, so a read and a write in one process cannot interleave; Prisma has its own rule, `prisma-read-modify-write`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to fix it

Make the database do the arithmetic in one statement: `$inc`, Sequelize `increment`, TypeORM `increment`, `UPDATE accounts SET balance = balance - $1 WHERE id = $2 AND balance >= $1`, or Redis `INCRBY`/`INCRBYFLOAT`/`HINCRBY`. When the new value needs more logic than one statement can hold, read the row with a lock inside a transaction, or add a version column the write checks so a stale write fails.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "check-then-update-race": "off" }
}
```
