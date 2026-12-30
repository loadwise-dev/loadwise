---
section: Fixed
---

Drizzle index checks now use the final column definition when a spread is overridden. A replaced primary key or unique constraint can no longer hide a missing index on a foreign key.
