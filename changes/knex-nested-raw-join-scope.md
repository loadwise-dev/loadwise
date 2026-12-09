---
section: Fixed
---

Check protected tables inside a recognizable parenthesized raw Knex join target or derived SELECT.
CTE names visible at a query scope no longer count as physical tables, `VALUES` row lists contribute
no relations, and `IS [NOT] DISTINCT FROM` comparisons no longer introduce a relation, while tables
inside CTE bodies and schema-qualified references stay detectable.
