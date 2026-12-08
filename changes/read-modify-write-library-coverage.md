---
section: Changed
---

Reliability rule `check-then-update-race` now covers TypeORM, MikroORM, Drizzle, Knex, Objection, Kysely, the MongoDB driver (and `$set` updates), ioredis and node-redis, not only Mongoose and Sequelize. A read that locks the row (`lock`, `.forUpdate()`, `.for('update')`, `lockMode`, `.setLock()`), runs in a transaction, or loads a MikroORM entity with a version column stays quiet, and a Redis `GET` then `SET` of the same key stays quiet under `WATCH`.
