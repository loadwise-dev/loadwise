---
section: Changed
---

Security rule `mass-assignment` now also covers Drizzle, Knex, Kysely, MikroORM, Objection, the MongoDB driver, mysql and mysql2 `SET ?` queries, and postgres.js `sql(body)` in insert and update statements. Schema parses, field picks and named postgres.js columns stay clean.
