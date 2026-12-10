---
section: Changed
---

- `list-count-per-request` and `guard-query-per-request` now recognize MikroORM, Knex, Kysely, Objection, mysql2 and MongoDB driver queries.
- `orm-cartesian-include` now covers MikroORM `populate` under an explicit joined strategy and Objection `withGraphJoined`. Collection relations include one-to-many and many-to-many mappings. Expressions with unsupported relation names or excessive nesting are skipped.
  The MikroORM check applies its relation depth limit to nested objects and verifies that joined enum members come from MikroORM.
