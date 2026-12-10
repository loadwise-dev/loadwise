---
section: Added
---

Performance rule `orm-unused-count` flags a Sequelize `findAndCountAll`, MikroORM `findAndCount` or Objection `page`/`range` call whose total is never bound, so its extra COUNT query runs for nothing. No fix: a human picks the rows-only call.
