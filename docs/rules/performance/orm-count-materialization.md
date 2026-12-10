---
id: orm-count-materialization
title: orm-count-materialization
description: "An ORM, query builder or MongoDB query loads rows only to count them."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: inline
related: [drizzle-query-in-loop, orm-query-in-loop, typeorm-transaction-in-loop, typeorm-existence-materialization, typeorm-wide-projection]
---

## What it flags

`(await query).length` where the query only filters and orders, so the database could count instead. Covered: TypeORM `find`/`findBy`, Sequelize `findAll`, Mongoose `Model.find`, Knex and Kysely builders, MikroORM `find`/`findAll`, Drizzle `db.select().from(table)`, Objection `Model.query()` chains and MongoDB `collection.find().toArray()`. A query with joins, relations to populate, a projection (which may aggregate, as in Drizzle `select({ total: count() })`), a limit, grouping or distinct is left alone, since its row count is not a plain count. Prisma and pg (including postgres.js tagged queries) have their own rules. Not covered: better-sqlite3 and mysql2, whose count would be a rewrite of the SQL text, and Redis list reads such as `smembers(key).length` (SCARD), which are rare.

`orm-query-in-loop`, `drizzle-query-in-loop` and `orm-count-materialization` preserve the distinction between building a lazy statement and executing it. Counts with pagination, grouping, joins, hooks or scopes need particular care. TypeORM checks also identify entity reads used only for existence (`typeorm-existence-materialization`), unused wide columns in a direct DTO projection (`typeorm-wide-projection`), and a loop calling a local private helper that starts a transaction (`typeorm-transaction-in-loop`). Before changing a projection or an existence check, verify entity-load side effects. For per-row transactions, check rollback, ordering and error reporting before batching. The adapters recognize specific typed APIs. Custom methods with the same name, raw queries and wrappers often have different semantics.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-count-materialization": "off" }
}
```
