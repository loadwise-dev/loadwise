---
section: Added
---

Reliability rule `orm-transaction-client-escape` flags a write inside a transaction that runs on the outer handle instead of the transaction, for Knex, Objection, Drizzle, Kysely, postgres.js, Sequelize, Mongoose, the MongoDB driver, pg and mysql2. Performance rule `orm-transaction-in-loop` flags a loop over a private helper that opens one Prisma, MikroORM, Knex, Objection, Drizzle, Sequelize, Kysely, postgres.js, Mongoose, MongoDB, pg or mysql2 transaction per item. `external-call-in-transaction` now also follows Kysely, Objection, postgres.js and Mongoose `connection.transaction()` callbacks, and unmanaged mysql2, Sequelize and Knex transactions up to their commit. Sequelize findings stay quiet when the project enables CLS, and Mongoose findings when it enables `transactionAsyncLocalStorage`.
