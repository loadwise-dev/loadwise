---
section: Changed
---

Performance rules `unbounded-list-query`, `orm-deep-offset` and `count-then-page-serial` now cover more libraries. `unbounded-list-query` also checks Knex, Objection and Kysely select chains, MongoDB driver `find().toArray()`, and the literal `SELECT` text of mysql2, better-sqlite3 and postgres.js queries; these findings are contextual because the builders carry no schema to rule out a unique-column filter. `orm-deep-offset` also checks Kysely and Objection `offset()`, Objection `page()`, MikroORM `offset` options and query builders, MongoDB driver `skip`, mysql2 and better-sqlite3 `OFFSET ?` placeholders and postgres.js `offset ${n}`. `count-then-page-serial` also checks Sequelize `count()` with `findAll()`, Mongoose and MongoDB driver `countDocuments()` with `find()`, and MikroORM `count()` with `find()`, and fixes them with `Promise.all`.
