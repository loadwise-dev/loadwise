---
section: Changed
---

`sql-select-star-in-query` also reports Knex `.select('*')`, `.columns('*')`, `.distinct('*')`, `.first('*')` and `.select()` without arguments, an awaited, `.then()`-chained or async-returned Knex read that never picks columns, and Kysely `.selectAll()` on a `selectFrom` chain. Only chains that start at a recognised Knex or Kysely client count; writes, aggregates, subqueries, unread chains and builders that are never executed or consumed stay quiet. A projection cleared with `.clearSelect()` or `.clear('select'|'columns')` that a later step narrows with a column list stays quiet, while one left cleared is reported as `SELECT *`, and a `.clear()` target is only read when the binding is a `const`.
