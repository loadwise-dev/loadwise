---
section: Changed
---

- New reliability rule `mongodb-uncast-id` flags a MongoDB driver filter (`find`, `findOne`, `updateOne`, `deleteOne`, the other filter methods and `aggregate()` `$match` stages) that compares `_id` to a string variable (directly or through `$eq`, `$ne`, `$in` or `$nin`) when the collection is typed with an ObjectId `_id` or is filtered by ObjectId elsewhere in the same file. The driver never casts, so such a filter matches nothing.
- New reliability rule `mysql-last-insert-id-on-pool` flags `SELECT LAST_INSERT_ID()` right after an INSERT on a mysql2 promise pool, a Knex instance or a Kysely instance. A pool can run the two queries on different connections, so the lookup can return another insert's ID; transactions, checked-out connections and handles received as parameters are left alone.
- New performance rule `orm-load-then-save` flags a Sequelize (`findByPk`, `findOne({ where })`) or Mongoose (`findById`, `findOne`) record loaded only to change a few scalar fields and `save()` it, where one `update()` or `updateOne()` would do. It stays quiet when the project has save hooks, save middleware, custom validators, optimistic versioning or a virtual among the changed fields, and for Mongoose counters, whose `$inc` skips update validators.
