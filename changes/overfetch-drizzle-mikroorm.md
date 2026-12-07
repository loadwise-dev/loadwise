---
section: Changed
---

Performance rule `list-query-overfetch` now covers Drizzle and MikroORM: `db.select().from(table)` with no field map, `db.query.<table>.findMany()` without `columns`, and `em.find`/`em.findAll` without `fields` or `exclude` are flagged when the table or entity has JSON, binary or large text columns. A `limit` of 100 or less, a lookup of one row, and tables or entities that cannot be resolved stay quiet.
