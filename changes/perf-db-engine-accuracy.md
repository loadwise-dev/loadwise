---
section: Fixed
---

- `perf db` on MySQL now names each `--queries` statement it could not explain with the reason, counts the sampled slow statements it could not explain, and prints each unreadable `performance_schema` note once with the server's reason instead of the same sentence up to four times.
- `perf db` stops with a clear message on MySQL before 8.0.13 and on MariaDB, which lack a column its index read needs, instead of failing with `Unknown column 'EXPRESSION'`.
- MySQL `db-unused-index` no longer suggests dropping the only index behind a foreign key, which MySQL refuses.
- PostgreSQL `db` no longer suggests dropping an index attached to a partitioned index, and its suggested index name skips a name an existing index already holds.
- `perf db` now finds a MySQL full table scan when the query names the table by an alias, and a SQLite scan whose plan also sorts for `ORDER BY`.
- A plan filter that joins columns with `OR` no longer becomes one composite index suggestion.
- A MongoDB collection scan that examined fewer than 10,000 documents is now contextual, like a scan of a small relational table.
- `perf db` messages no longer redact the user name or host inside other words (`postgres` in "PostgreSQL"), no longer repeat a file error's code, and `--engine sqlite` reports a missing `--queries` file as "Could not read the --queries file." `--analyze` without `--queries` is now a usage error.
