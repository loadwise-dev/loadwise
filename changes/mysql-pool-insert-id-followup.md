---
section: Fixed
---

`mysql-last-insert-id-on-pool` recognizes ID lookups on a mysql2 pool inside an inline INSERT callback, including destructured pool bindings and aliased callback types, and keeps const aliases of function parameters quiet.
