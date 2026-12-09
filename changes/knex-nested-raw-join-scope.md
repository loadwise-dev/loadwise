---
section: Fixed
---

Check protected tables inside a recognizable parenthesized raw Knex join target or derived SELECT.
CTE names visible at a query scope no longer count as physical tables: quoted names bind by their own
case rules, a non-recursive binding covers later bodies and the ambiguous self-reference of a compound
`UNION` body that SQLite and SQL Server read without the `RECURSIVE` keyword, `VALUES` row lists
contribute no relations, and `IS [NOT] DISTINCT FROM` comparisons no longer introduce a relation.
Output labels are not `FROM` clauses, `WITH ... TABLE table_name` and redundantly parenthesized queries
expose their source, and bare self-references, tables inside CTE bodies and schema-qualified references
stay detectable.
