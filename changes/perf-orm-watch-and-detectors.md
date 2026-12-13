---
section: Fixed
---

- Watch mode and the editor no longer keep stale ORM findings after an entity, schema or model file changes while the handler file stays the same.
- `orm-unbounded-list` no longer reports lists behind an emptiness check, page-like parameter names, Drizzle `and(...)` filters on a unique column, TypeORM `Equal`/`In` filters, Sequelize array id filters, or raw SQL that pins one row with `AND`, and now reports TypeORM `findAndCount`, `EntityManager` lists and `MoreThan`/`Not` filters.
- ORM checks now recognise Sequelize v7 (`@sequelize/core`), every MikroORM driver package and `@mikro-orm/decorators`, and scoped TypeORM forks.
- TypeORM loops now report `decrement`, `softDelete`, `remove`, `restore` and `EntityManager` reads, and the update suggestion keeps every counter when several change.
- `orm-unbounded-list` still accepts an id-list length check against an imported constant or a config value as a size cap, and treats an imported cap of 0 or 1 as an emptiness check. The TypeORM update suggestion prints a raw SQL counter expression only for an unrenamed lowercase or snake_case column, since an unquoted camelCase name fails on PostgreSQL.
- Row materialisation reads Drizzle and Sequelize unique columns, and Prisma aggregate checks read multi-file schemas and ignore commented-out preview features.
