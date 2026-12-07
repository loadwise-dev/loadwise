---
section: Changed
---

Performance rule `list-query-overfetch` now covers Sequelize `findAll` and `findAndCountAll` without `attributes` on models with `JSON`, `JSONB`, `BLOB` or `TEXT` columns, and awaited Mongoose `find()` without `.select()` or a projection on schemas with `Buffer`, `Mixed`, `Map` or subdocument-array fields. Small numeric limits, unreadable options and unresolved models stay quiet.
