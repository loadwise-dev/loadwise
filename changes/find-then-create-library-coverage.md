---
section: Changed
---

Reliability rule `find-then-create-race` now also covers Sequelize, Mongoose, the MongoDB driver, MikroORM, Knex, Kysely and Objection lookups followed by an insert of the same key, and Redis `get`/`exists` followed by a `set` of a marker without `NX`. Unique keys come from Sequelize, Mongoose and MikroORM models; Knex, Kysely and Objection findings are contextual unless a migration proves the key unique, and MongoDB driver findings are always contextual.
