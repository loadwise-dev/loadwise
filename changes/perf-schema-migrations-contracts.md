---
section: Fixed
---

- Schema, migration and driver discovery no longer climbs past the project: a `package.json` in the home folder, or one above the Git repository, is no longer treated as the project, so a project without its own `package.json` stops picking up other projects' migrations.
- `loadwise rel contracts` no longer runs out of memory on an OpenAPI document whose schemas share sub-schemas through many `$ref`s; past 50,000 fields per body the comparison is reported as incomplete (exit 2).
- `loadwise rel contracts` now reports a changed GraphQL or NestJS DTO file it cannot parse as an incomplete comparison (exit 2) instead of exiting 0, reads Apollo Federation 2 subgraphs that start with `extend schema @link(...)`, and reads the legacy `implements A, B` form.
- `loadwise rel contracts` now compares Protobuf `repeated` fields by element wire type and `map<K, V>` fields by key and value wire types, and reads tRPC baseline files in batches instead of one `git show` per file.
- `loadwise rel migrations` no longer crashes on a `package.json` whose `prisma.schema` is not a string or whose `dependencies` is not an object.
- `loadwise rel migrations` stops expanding migration helpers after 5,000 helper steps and operations per file and prints a note, instead of taking seconds on files whose helpers call each other many times; a helper declared inside `up` is read once instead of twice.
- `loadwise rel migrations` now reads TypeORM `new TableIndex({ isConcurrent: true })` as a concurrent index, treats MySQL `CREATE TABLE IF NOT EXISTS`, Knex `createTableIfNotExists` and TypeORM `createTable(table, true)` as possibly existing tables, as PostgreSQL and SQLite already did, and classifies SQLite `WITH ... UPDATE/INSERT/DELETE` statements as data.
- `migration-mysql-table-copy` no longer reports a statement that states `ALGORITHM=INSTANT` or `ALGORITHM=INPLACE`: MySQL refuses such a change instead of copying the table.
- `migration-volatile-default` no longer reports `date_part`, `extract`, `left`, `right`, `lpad`, `rpad`, `split_part` and `nullif` defaults, and its suggested `SET DEFAULT` keeps an argument placeholder instead of dropping the arguments.
- `loadwise rel migrations` warns about a `loadwise-reviewed` comment that names a `migration-` rule that does not exist, skips `migrations` folders under `fixtures`, `__fixtures__`, `examples` and `out` and deeper than six levels unless named explicitly.
- Migration index replay now sorts unpadded version numbers (`V2__`, `V10__`) numerically, reads TypeORM `DROP COLUMN "x"` inside template literals and every `ALTER TABLE` in code written without semicolons, notices edits to existing migration files in the editor and watch mode, and recognizes the same PostgreSQL and MySQL driver packages as migration discovery.
- Mongoose fields declared with `index: 1`, `index: -1` or `expires` now count as indexed.
