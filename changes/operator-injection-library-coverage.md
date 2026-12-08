---
section: Changed
---

- Security rule `nosql-operator-injection` now checks MikroORM entity managers and repositories with every driver, SQL included (`em.find(User, { email: req.body.email })`), and TypeORM `MongoRepository` and `MongoEntityManager`, including the `where` of find options. Its message now says "query filter value" instead of "MongoDB filter value", and a `typeof value === 'string'` check before the query now clears the value.
- New security rule `prisma-operator-injection` flags request data that can be an object, such as `{ "not": "" }`, used as a field value in a Prisma `findFirst`, `findFirstOrThrow`, `findMany`, `count`, `updateMany`, `updateManyAndReturn` or `deleteMany` `where`, where Prisma reads it as a filter. No fix: a human decides.
- New security rule `mysql-object-placeholder-injection` flags request data that can be an object bound to a `?` placeholder in `mysql` or `mysql2` `query()`, which expands it into `` `key` = value `` pairs (the known `WHERE password = ?` bypass). No fix: a human decides.
