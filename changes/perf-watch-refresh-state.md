---
section: Fixed
---

- `perf --watch` and the editor no longer drop `unbounded-module-cache` findings after the first refresh, and `service-query-in-loop` and `guard-query-per-request` now follow edits to the helpers and guard registrations they depend on instead of keeping results from before the edit.
- `unbounded-module-cache` scans files with many module-level tables faster, and `guard-query-per-request` no longer scans the project directory for a guard whose call is not a database query.
