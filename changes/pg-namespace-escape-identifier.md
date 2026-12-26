---
section: Fixed
---

`pg-dynamic-query-text` recognizes `escapeIdentifier` when `pg` is loaded with `import * as pg from 'pg'` or `require('pg')`, so an identifier escaped by the driver is no longer reported.
