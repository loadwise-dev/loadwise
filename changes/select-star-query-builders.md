---
section: Changed
---

`sql-select-star-in-query` also reports Knex `.select('*')`, `.columns('*')`, `.distinct('*')`, `.first('*')` and `.select()` without arguments, an awaited, `.then()`-chained or async-returned Knex read that never picks columns, and Kysely `.selectAll()` on a `selectFrom` chain. Only chains that start at a recognised Knex or Kysely client count; writes, aggregates, subqueries, a cleared projection (`.clearSelect()` or `.clear('select'|'columns')`) and unread chains stay quiet.
