---
section: Added
---

Reliability rule `orm-unfiltered-write` flags an update or delete with no filter at all in Prisma (`updateMany`, `deleteMany`), Mongoose and the MongoDB driver (empty filter), MikroORM (`nativeUpdate`, `nativeDelete` with `{}`), Knex, Objection, Kysely and the TypeORM query builder (direct chains with no `where`), and literal `DELETE` or `UPDATE` statements without `WHERE` sent through pg, mysql2, better-sqlite3 or postgres.js. Builders kept in variables, unknown chain steps and receivers without library types stay quiet; writes in tests, seeds and migrations are contextual.
