---
section: Fixed
---

Recognize PostgreSQL row materialization with `= ANY(...)` array parameters and simple alternate `OR` filters, including one group around the entire filter. postgres.js checks continue to skip opaque arrays and arrays of query fragments.
