---
section: Changed
---

- `list-count-per-request` and `guard-query-per-request` now recognize MikroORM, Knex, Kysely, Objection, mysql2 and MongoDB driver queries.
- `orm-cartesian-include` now covers MikroORM `populate` under an explicit joined strategy and Objection `withGraphJoined`. Expressions with unsupported relation names or excessive nesting are skipped.
