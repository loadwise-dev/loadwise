---
section: Changed
---

`orm-query-in-loop` now reports per-item writes in Sequelize (`create`, `update`, `destroy`, `upsert`, `save`, `increment`), Mongoose (`create`, `updateOne`, `deleteOne`, `findByIdAndUpdate` and the other single writes, and `Document.save()`, contextual because of save middleware), MikroORM (`nativeInsert`, `nativeUpdate`, `nativeDelete`, `upsert`, `flush`) and Kysely insert, update and delete builders, plus awaited Objection query chains, mysql2 `query`/`execute`, MongoDB driver reads and writes, and awaited postgres.js `sql` tagged templates. Calls that already carry the whole list (`IN (?)`, `$in`, an array `where`, `values(rows)`, `= any(${ids})`) stay quiet. `service-query-in-loop` now follows project helpers into Knex, Kysely, Objection, mysql2 and MongoDB calls.
