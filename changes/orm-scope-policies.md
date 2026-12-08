---
section: Added
---

Row-scope policies now cover TypeORM, Sequelize, Mongoose, the MongoDB driver, MikroORM and Knex. New `typeormScopes`, `sequelizeScopes`, `mongooseScopes`, `mongodbScopes`, `mikroOrmScopes` and `knexScopes` policy sections drive the security rules `typeorm-scope-unverified`, `sequelize-scope-unverified`, `mongoose-scope-unverified`, `mongodb-scope-unverified`, `mikro-orm-scope-unverified` and `knex-scope-unverified`, which report a read or write on a configured model, collection or table whose filter does not pin the scoped field to the trusted authorization helper. Sequelize default and named scopes, MikroORM default filters and Mongoose schema middleware count as proof.
