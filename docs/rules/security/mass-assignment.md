---
id: mass-assignment
title: mass-assignment
description: "An unfiltered request body reaches a persistence operation."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

The whole request body reaches a database write, or an entity that the ORM persists later:

- Prisma `create`, `update`, `upsert` and the `*Many` writes, through `data`;
- TypeORM `save`, `insert`, `create`, `upsert`, `update` and `merge`;
- Mongoose `create`, `new Model(...)`, `set`, `Object.assign(document, ...)`, `findByIdAndUpdate`, `findOneAndUpdate`, `update`, `updateOne`, `updateMany` and `replaceOne`;
- Sequelize `create`, `update` and `bulkCreate` without a `fields` option;
- Drizzle `insert(t).values(...)` and `update(t).set(...)`;
- Knex `insert`, `update` and `onConflict().merge(...)`;
- Kysely `insertInto(t).values(...)` and `updateTable(t).set(...)`;
- MikroORM `em.create(Entity, ...)`, `repository.create(...)`, `em.assign(entity, ...)` and `wrap(entity).assign(...)`;
- Objection `insert`, `patch`, `update`, `insertGraph`, `upsertGraph` and their `AndFetch` forms;
- the MongoDB driver `insertOne`, `replaceOne`, `findOneAndReplace`, and `updateOne`, `updateMany` or `findOneAndUpdate` with the body as `$set`, `$setOnInsert` or the whole update;
- mysql and mysql2 `query` with literal SQL text whose `SET ?` or `ON DUPLICATE KEY UPDATE ?` placeholder binds the body, since the driver expands an object into a column for each key;
- postgres.js `` sql`insert into t ${sql(body)}` `` and `` sql`update t set ${sql(body)}` ``.

Decorated DTO classes, schema parses and explicit field picks are clean, as are postgres.js `sql(body, 'name', 'email')` with named columns and mysql2 `execute`, which does not expand objects. A query builder or driver is recognised only through its import, a `const` created by its factory, or its installed types, so an untyped receiver stays quiet.

Not covered: node-postgres and better-sqlite3 bind only positional values or the named parameters a statement lists, so a body object never becomes a column list. Redis has no column model, so `hset(key, body)` is a different problem.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mass-assignment": "off" }
}
```
