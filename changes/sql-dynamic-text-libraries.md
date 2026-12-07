---
section: Changed
---

- Security rule `pg-dynamic-query-text` covers postgres.js: `sql.unsafe(text)` with request data in the text is reported, while the `sql` tagged template stays quiet.
- Security rule `knex-raw-dynamic-text` covers Objection's `raw(text)` export and `Model.raw(text)`.
- New security rules `sqlite-dynamic-query-text` (better-sqlite3, sqlite3, `sqlite` and `node:sqlite`), `kysely-sql-raw-dynamic` (`sql.raw`, `CompiledQuery.raw`, and request values in `sql.lit`, `sql.ref`, `sql.id` and `sql.table`) and `mikro-orm-dynamic-query-text` (`em.execute`, `getConnection().execute`, `raw`, `sql.raw` and text query-builder conditions) flag SQL text built from a runtime value. Request data makes a finding default; assembled text with no traced part is contextual.
