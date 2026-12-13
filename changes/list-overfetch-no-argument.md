---
section: Fixed
---

`list-query-overfetch` now reports a Prisma `findMany()` or TypeORM `find()` called with no argument on a model with large columns, which loads every column of every row; a non-literal options argument stays unreported because it may carry a projection.
