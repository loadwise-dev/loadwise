---
section: Changed
---

`sql-select-star-in-query` also reports Knex `.select('*')`, `.columns('*')` and `.select()` without arguments, an awaited or `.then()`-chained Knex read that never picks columns, and Kysely `.selectAll()` on a `selectFrom` chain. Only chains that start at a recognised Knex or Kysely client count; writes, aggregates, subqueries and unread chains stay quiet.
