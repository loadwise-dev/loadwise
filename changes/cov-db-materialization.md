---
section: Added
---

- Performance rules `orm-first-materialization`, `orm-filter-materialization` and `orm-top-k-materialization` flag an unbounded TypeORM, Sequelize, Mongoose, MikroORM, MongoDB, Knex, Kysely, Drizzle or Objection list read whose result is used only for its first row, filtered by one literal field, or sorted and truncated; `orm-first-materialization` also covers better-sqlite3 `statement.all()[0]`. Reads whose filter pins a key, or that the rule cannot read, stay quiet. Top-k advice skips known text fields.
- Performance rule `orm-count-for-existence` flags a TypeORM, Sequelize, Mongoose, MikroORM or MongoDB count compared with zero, where reading one match would answer the question. The advice keeps the condition true for the same presence or absence of a match.
- `orm-count-materialization` now also covers MikroORM, Drizzle, Objection and MongoDB reads, and the `pg-count-materialization`, `pg-first-materialization`, `pg-filter-materialization` and `pg-top-k-materialization` rules cover postgres.js tagged queries.

The first-row guidance preserves the query's ordering and result shape. The TypeORM filter guidance preserves every alternative in an OR filter.
