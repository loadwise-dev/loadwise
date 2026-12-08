---
section: Changed
---

Connection lifecycle rules cover more database libraries. `pool-created-per-request-or-item` now recognizes ioredis, mysql2, postgres.js, Knex, Sequelize, TypeORM `DataSource`, Drizzle given a connection string, MikroORM `init`, Mongoose `createConnection` and better-sqlite3. `db-pool-client-not-released` now also checks postgres.js `reserve()`, unmanaged Knex, Sequelize and Kysely transactions, MongoDB and Mongoose sessions, and mysql2 callback `getConnection()`. `pool-without-connection-timeout` now checks the pg pools TypeORM postgres data sources and Drizzle's node-postgres driver build. New reliability rule `mysql-session-on-pool` reports `BEGIN`, `COMMIT`, `GET_LOCK` and `LOCK TABLES` sent through a mysql2 or mysql pool.
Ownership helpers can receive transaction and session options without being mistaken for database queries that borrow the resource.
