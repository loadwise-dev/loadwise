---
section: Fixed
---

- A MySQL or MongoDB `--schema` snapshot written by `perf db` now matches its tables and collections, so the index rules use its row counts and live indexes instead of saying the table size is unknown. A PostgreSQL table outside `public` matches too when no other schema has a table with the same name.
- `index-redundant-prefix` no longer disappears from the editor and `perf --watch` after the first refresh.
- The expression-index suggestion no longer corrupts the SQL when the function name contains the column name, such as `date(date)`.
- `redis-command-in-loop` offers the single-key batch form (`hmget`, `smismember`, `sadd` and similar) only when every item uses the same key; otherwise it suggests a pipeline.
